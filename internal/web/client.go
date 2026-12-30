package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/1942ILSX/Esperanto/core"
)

const pluginHeader = "X-Esperanto-Plugins"

const retryHint = "server unreachable or response interrupted; if this was a write, retry with the same --request-id"

var _ core.Executor = (*Client)(nil)

// ClientConfig configures a remote Esperanto HTTP client.
type ClientConfig struct {
	Origin     string
	Token      string
	Project    core.Project
	HTTPClient *http.Client
}

// String redacts Token so logging ClientConfig never exposes secrets.
func (c ClientConfig) String() string {
	return fmt.Sprintf("ClientConfig{Origin:%q, Project:%+v, HasToken:%v, HasHTTPClient:%v}",
		c.Origin, c.Project, c.Token != "", c.HTTPClient != nil)
}

// GoString redacts Token for %#v formatting.
func (c ClientConfig) GoString() string {
	return c.String()
}

// Client implements core.Executor against a remote Esperanto HTTP server.
type Client struct {
	origin  *url.URL
	token   string
	project core.Project
	http    *http.Client
}

// String redacts token so logging Client never exposes secrets.
func (c Client) String() string {
	origin := ""
	if c.origin != nil {
		origin = c.origin.String()
	}
	return fmt.Sprintf("Client{Origin:%q, Project:%+v, HasToken:%v}",
		origin, c.project, c.token != "")
}

// GoString redacts token for %#v formatting.
func (c Client) GoString() string {
	return c.String()
}

// NewClient validates Origin and Token and returns a Client that never follows
// HTTP redirects.
func NewClient(cfg ClientConfig) (*Client, error) {
	origin, err := ParseOrigin(cfg.Origin)
	if err != nil {
		return nil, err
	}
	if !ValidToken(cfg.Token) {
		return nil, errors.New("a valid authentication token is required")
	}
	if cfg.Project.ID != "" && !ValidToken(cfg.Project.ID) {
		return nil, errors.New("invalid project ID")
	}
	var hc http.Client
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	} else {
		hc.Timeout = 60 * time.Second
	}
	hc.Jar = nil
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		origin:  origin,
		token:   cfg.Token,
		project: cfg.Project,
		http:    &hc,
	}, nil
}

// Origin returns the canonical, credential-free origin validated by NewClient.
func (c *Client) Origin() string { return c.origin.String() }

// CheckProject queries GET /api/v1/project to confirm connectivity,
// authentication, API version compatibility, and project identity.
func (c *Client) CheckProject(ctx context.Context) (core.Project, error) {
	return c.checkProject(ctx, false)
}

// CheckUI additionally requires a host that serves browser assets.
func (c *Client) CheckUI(ctx context.Context) (core.Project, error) {
	return c.checkProject(ctx, true)
}

func (c *Client) checkProject(ctx context.Context, requireUI bool) (core.Project, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin.String()+api+"project", nil)
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: "could not construct project check request"}
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.token)
	httpReq.Header.Set(VersionHeader, APIVersion)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "server unreachable or response interrupted"}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "unexpected redirect from server"}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "server unreachable or response interrupted"}
	}
	if resp.StatusCode != http.StatusOK {
		return core.Project{}, decodeServerError(resp.StatusCode, resp.Header, body, "")
	}
	if int64(len(body)) > maxResponse {
		return core.Project{}, &core.Error{Code: core.ErrTooLarge, Message: "server response exceeds the size limit"}
	}
	if single(resp.Header, VersionHeader) != APIVersion {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: "incompatible server API version"}
	}
	if !isJSON(resp.Header) {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "server returned non-JSON response"}
	}
	var proj core.Project
	if derr := decodeBytes(body, maxResponse, &proj); derr != nil {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "server returned an invalid project response"}
	}
	if !ValidToken(proj.ID) || proj.Name == "" {
		return core.Project{}, &core.Error{Code: core.ErrInternal, Message: "server returned an incomplete project identity"}
	}
	if c.project.ID != "" && proj.ID != c.project.ID {
		return core.Project{}, &core.Error{Code: core.ErrConflict, Message: "server project ID does not match client configuration"}
	}
	if c.project.Name != "" && proj.Name != c.project.Name {
		return core.Project{}, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("server project %q does not match requested project %q", proj.Name, c.project.Name),
		}
	}
	if requireUI && single(resp.Header, uiHeader) == "none" {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "this server is API-only and does not host a Web UI"}
	}
	return proj, nil
}

// Execute sends one core.Request to POST /api/v1/execute and preserves
// structured *core.Error responses returned by the server.
func (c *Client) Execute(ctx context.Context, req core.Request) (core.Result, error) {
	if c.project.ID == "" {
		return core.Result{}, &core.Error{
			Code:      core.ErrInvalid,
			Message:   "client project ID is required",
			RequestID: req.RequestID,
		}
	}
	if err := req.ValidateText(); err != nil {
		return core.Result{}, &core.Error{Code: core.ErrInvalid, Message: err.Error(), RequestID: req.RequestID}
	}
	payload, err := encode(req)
	if err != nil {
		return core.Result{}, &core.Error{
			Code:      core.ErrInvalid,
			Message:   "could not encode request",
			RequestID: req.RequestID,
		}
	}
	if len(payload) > maxRequest {
		return core.Result{}, &core.Error{
			Code:      core.ErrTooLarge,
			Message:   "JSON body exceeds the size limit.",
			RequestID: req.RequestID,
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin.String()+api+"execute", bytes.NewReader(payload))
	if err != nil {
		return core.Result{}, &core.Error{
			Code:      core.ErrInvalid,
			Message:   "could not construct execute request",
			RequestID: req.RequestID,
		}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.token)
	httpReq.Header.Set(VersionHeader, APIVersion)
	httpReq.Header.Set(ProjectHeader, c.project.ID)
	httpReq.Header.Set(pageInfoHeader, "1")
	httpReq.Header.Set(historyHeader, "1")
	httpReq.Header.Set(reviewContextHeader, "1")
	httpReq.Header.Set(pluginHeader, "1")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return core.Result{}, &core.Error{
			Code:      core.ErrUnavailable,
			Message:   retryHint,
			RequestID: req.RequestID,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return core.Result{}, &core.Error{
			Code:      core.ErrUnavailable,
			Message:   "unexpected redirect from server; if this was a write, retry with the same --request-id",
			RequestID: req.RequestID,
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return core.Result{}, &core.Error{
			Code:      core.ErrUnavailable,
			Message:   retryHint,
			RequestID: req.RequestID,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return core.Result{}, decodeServerError(resp.StatusCode, resp.Header, body, req.RequestID)
	}
	if int64(len(body)) > maxResponse {
		return core.Result{}, &core.Error{
			Code:      core.ErrTooLarge,
			Message:   "server response exceeds the size limit",
			RequestID: req.RequestID,
		}
	}
	if single(resp.Header, VersionHeader) != APIVersion {
		return core.Result{}, &core.Error{
			Code:      core.ErrInvalid,
			Message:   "incompatible server API version",
			RequestID: req.RequestID,
		}
	}
	if !isJSON(resp.Header) {
		return core.Result{}, &core.Error{
			Code:      core.ErrUnavailable,
			Message:   retryHint,
			RequestID: req.RequestID,
		}
	}

	var result core.Result
	if derr := decodeBytes(body, maxResponse, &result); derr != nil {
		return core.Result{}, &core.Error{
			Code:      core.ErrUnavailable,
			Message:   retryHint,
			RequestID: req.RequestID,
		}
	}
	// Older hosts silently ignored Offset on thread reads.
	if req.Op == core.OpThread && req.Offset != result.Offset {
		return core.Result{}, &core.Error{
			Code:      core.ErrConflict,
			Message:   "server did not return the requested thread page",
			RequestID: req.RequestID,
		}
	}
	if !result.Matches(c.project, req.RequestID) {
		return core.Result{}, &core.Error{
			Code:      core.ErrConflict,
			Message:   "server response did not match the expected project, schema, or request ID",
			RequestID: req.RequestID,
		}
	}
	return result, nil
}

func decodeServerError(httpStatus int, h http.Header, body []byte, requestID string) *core.Error {
	if int64(len(body)) <= maxResponse && isJSON(h) {
		var f failure
		if decodeBytes(body, maxResponse, &f) == nil && f.Error != nil && f.Error.Code != "" {
			if f.Error.RequestID == "" {
				f.Error.RequestID = requestID
			}
			return f.Error
		}
	}
	return &core.Error{
		Code:      errorCodeForStatus(httpStatus),
		Message:   http.StatusText(httpStatus),
		RequestID: requestID,
	}
}
