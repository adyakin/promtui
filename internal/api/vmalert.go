package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type VMAlert struct {
	ID         string
	Name       string
	RuleID     string `json:"rule_id"`
	GroupID    string `json:"group_id"`
	Expression string
	ActiveAt   time.Time
	Labels     map[string]string
}

type VMAlertRef struct {
	GroupID, AlertID string
}

// ParseVMAlertRef extracts IDs without using the generator URL as a destination.
func ParseVMAlertRef(raw string) (VMAlertRef, error) {
	u, err := url.Parse(raw)
	if err != nil || !httpOrigin(u) || !strings.HasSuffix(u.Path, "/alert") {
		return VMAlertRef{}, errors.New("Invalid vmalert generator URL")
	}
	values, err := url.ParseQuery(u.RawQuery)
	group, alert := values["group_id"], values["alert_id"]
	if err != nil || len(group) != 1 || len(alert) != 1 || !vmID(group[0]) || !vmID(alert[0]) {
		return VMAlertRef{}, errors.New("Invalid vmalert generator IDs")
	}
	return VMAlertRef{GroupID: group[0], AlertID: alert[0]}, nil
}

func httpOrigin(u *url.URL) bool {
	return u != nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}

func vmID(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

var (
	ErrVMAlertNotFound    = errors.New("alert not found")
	ErrVMAlertUnavailable = errors.New("source unavailable")
	ErrVMAlertAuth        = errors.New("authentication or TLS error")
	ErrVMAlertResponse    = errors.New("invalid API response")
	ErrVMAlertTimeout     = errors.New("request timed out")
)

// VMAlert fetches a single alert from vmalert only when requested by a user
// action. The endpoint returns the alert object directly, not a data envelope.
func (c Client) VMAlert(ctx context.Context, ref VMAlertRef) (VMAlert, error) {
	form := url.Values{"group_id": {ref.GroupID}, "alert_id": {ref.AlertID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/alert?"+form.Encode(), nil)
	if err != nil || !httpOrigin(req.URL) {
		return VMAlert{}, fmt.Errorf("%w: invalid vmalert API URL", ErrVMAlertUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	client := *c.HTTP
	// Never follow a redirect to a destination other than the configured API.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return VMAlert{}, vmAlertRequestError(err)
	}
	defer res.Body.Close()
	switch code := res.StatusCode; {
	case code == http.StatusNotFound || code == http.StatusGone:
		return VMAlert{}, ErrVMAlertNotFound
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return VMAlert{}, fmt.Errorf("%w: HTTP %d", ErrVMAlertAuth, code)
	case code == http.StatusRequestTimeout || code == http.StatusGatewayTimeout:
		return VMAlert{}, fmt.Errorf("%w: HTTP %d", ErrVMAlertTimeout, code)
	case code >= 500:
		return VMAlert{}, fmt.Errorf("%w: HTTP %d", ErrVMAlertUnavailable, code)
	case code/100 != 2:
		return VMAlert{}, fmt.Errorf("%w: HTTP %d", ErrVMAlertResponse, code)
	}
	const bound = 256 << 10
	body, err := io.ReadAll(io.LimitReader(res.Body, bound+1))
	if err != nil {
		return VMAlert{}, vmAlertRequestError(err)
	}
	if len(body) > bound {
		return VMAlert{}, fmt.Errorf("%w: vmalert response exceeds 256 KiB", ErrVMAlertResponse)
	}
	var out VMAlert
	if json.Unmarshal(body, &out) != nil {
		return VMAlert{}, fmt.Errorf("%w: malformed vmalert alert", ErrVMAlertResponse)
	}
	if out.ID != ref.AlertID || out.GroupID != ref.GroupID || !vmID(out.RuleID) {
		return VMAlert{}, fmt.Errorf("%w: missing or mismatched vmalert alert IDs", ErrVMAlertResponse)
	}
	return out, nil
}

func vmAlertRequestError(err error) error {
	var netErr net.Error
	var certErr *tls.CertificateVerificationError
	var hostnameErr x509.HostnameError
	var recordErr tls.RecordHeaderError
	var alertErr tls.AlertError
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrVMAlertTimeout
	case errors.Is(err, http.ErrSchemeMismatch), errors.As(err, &certErr), errors.As(err, &hostnameErr),
		errors.As(err, &recordErr), errors.As(err, &alertErr):
		return ErrVMAlertAuth
	}
	return ErrVMAlertUnavailable
}
