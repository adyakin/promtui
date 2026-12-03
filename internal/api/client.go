// Package api owns the Prometheus HTTP envelope and wire formats.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/prometheus/common/model"
)

type Response struct {
	Value    model.Value
	Warnings []string
	Partial  bool
}

var ErrQueryResponseTooLarge = errors.New("response exceeds 32 MiB; narrow the query or time range")

// QueryHTTPError carries the status of an unsuccessful query response.
type Client struct {
	Base string
	HTTP *http.Client
}

func (c Client) base() string {
	base := strings.TrimRight(c.Base, "/")
	if !strings.HasSuffix(base, "/api/v1") {
		base += "/api/v1"
	}
	return base
}
func (c Client) Query(ctx context.Context, ranged bool, form url.Values) (Response, error) {
	path := "/query"
	if ranged {
		path = "/query_range"
	}
	return c.query(ctx, http.MethodPost, path, form)
}

func (c Client) QueryRange(ctx context.Context, form url.Values) (Response, error) {
	return c.query(ctx, http.MethodGet, "/query_range", form)
}

func (c Client) query(ctx context.Context, method, path string, form url.Values) (Response, error) {
	endpoint := c.base() + path
	var body io.Reader
	if method == http.MethodGet {
		endpoint += "?" + form.Encode()
	} else {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return Response{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = res.Body.Close() }()
	const maxBody = 32 << 20
	buf, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return Response{}, err
	}
	if len(buf) > maxBody {
		return Response{}, ErrQueryResponseTooLarge
	}
	var env struct {
		Status, ErrorType, Error string
		Warnings, Infos          []string
		IsPartial                bool
		Data                     struct {
			ResultType string
			Result     json.RawMessage
		}
	}
	if err = json.Unmarshal(buf, &env); err != nil {
		return Response{}, &ResponseError{StatusCode: res.StatusCode,
			Message: fmt.Sprintf("HTTP %s: invalid Prometheus response: %s", res.Status, err), Err: err}
	}
	if res.StatusCode/100 != 2 || env.Status != "success" {
		return Response{}, &ResponseError{StatusCode: res.StatusCode,
			Message: fmt.Sprintf("HTTP %s: %s: %s", res.Status, env.ErrorType, env.Error)}
	}
	out := Response{Warnings: append(env.Warnings, env.Infos...), Partial: env.IsPartial}
	if env.IsPartial {
		out.Warnings = append(out.Warnings, "backend returned partial results")
	}
	switch env.Data.ResultType {
	case "vector":
		out.Value = new(model.Vector)
	case "matrix":
		out.Value = new(model.Matrix)
	case "scalar":
		out.Value = new(model.Scalar)
	case "string":
		out.Value = new(model.String)
	default:
		return Response{}, fmt.Errorf("unsupported result type %q", env.Data.ResultType)
	}
	if string(env.Data.Result) == "null" {
		return Response{}, fmt.Errorf("missing query result")
	}
	err = json.Unmarshal(env.Data.Result, out.Value)
	return out, err
}
