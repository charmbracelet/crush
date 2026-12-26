package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/version"
	glua "github.com/yuin/gopher-lua"
)

const httpTimeout = 30 * time.Second

// httpResponse is what a plugin gets for a request.
type httpResponse struct {
	status  int
	headers map[string]string
	body    []byte
}

func (r httpResponse) ok() bool { return r.status >= 200 && r.status < 300 }

// http implements crush.http(url, options). The response is one whatever its
// status; only a request that got none fails. on_body gets the body while it
// comes in, unless the status says that something went wrong: then the body is
// an explanation, which belongs into the response.
func (p *Plugin) http(L *glua.LState) int {
	address, err := webAddress(L.CheckString(1))
	if err != nil {
		return pushFailure(L, err)
	}
	s := optionsArg(L, 2)
	method := s.str("method", "")
	query := texts(s, "query")
	headers := texts(s, "headers")
	body := s.str("body", "")
	value := s.get("json")
	timeout := timeoutOption(s, httpTimeout)
	onBody := s.fn("on_body")
	checkOptions(L, 2, s)
	if value != glua.LNil {
		if body != "" {
			L.ArgError(2, "body and json both say what to send; use one of them")
		}
		body = string(luaToJSON(L, 2, value, false))
	}
	if method == "" {
		method = http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
	}
	req, err := http.NewRequestWithContext(p.ctx, strings.ToUpper(method), address, strings.NewReader(body))
	if err != nil {
		return pushFailure(L, err)
	}
	if len(query) > 0 {
		values := make(url.Values, len(query))
		for name, value := range query {
			values.Set(name, value)
		}
		if req.URL.RawQuery != "" {
			req.URL.RawQuery += "&"
		}
		req.URL.RawQuery += values.Encode()
	}
	req.Header.Set("User-Agent", "crush/"+version.Version)
	if value != glua.LNil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	// Go sends this one from its own field.
	req.Host = cmp.Or(req.Header.Get("Host"), req.Host)

	var raised error
	var stream func(ctx context.Context, chunk []byte) error
	if onBody != nil {
		stream = func(ctx context.Context, chunk []byte) error {
			raised = p.call(ctx, onBody, func(*glua.LState) []glua.LValue {
				return []glua.LValue{glua.LString(chunk)}
			}, nil)
			return raised
		}
	}
	res, err := await(p, L, func(ctx context.Context) (httpResponse, error) { return fetch(ctx, req, timeout, stream) })
	if err != nil {
		if raised != nil {
			L.Error(glua.LString(raised.Error()), 0)
		}
		return pushFailure(L, err)
	}
	table := toLua(L, map[string]any{
		"ok":      res.ok(),
		"status":  res.status,
		"headers": res.headers,
		"body":    res.body,
	}).(*glua.LTable)
	table.RawSetString("json", L.NewFunction(func(L *glua.LState) int { return pushJSON(L, string(res.body)) }))
	L.Push(table)
	return 1
}

// fetch makes a request. The body of a response goes to stream if there is
// one, which has the timeout start over with everything that arrives.
func fetch(ctx context.Context, req *http.Request, timeout time.Duration, stream func(ctx context.Context, chunk []byte) error) (httpResponse, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(timeout, func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	fail := func(err error) (httpResponse, error) {
		return httpResponse{}, fetchError(req, timeout, cmp.Or(context.Cause(ctx), err))
	}
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		return fail(err)
	}
	defer res.Body.Close()
	response := httpResponse{status: res.StatusCode, headers: make(map[string]string, len(res.Header))}
	for name, values := range res.Header {
		response.headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	if stream == nil || !response.ok() {
		if response.body, err = readLimited(res.Body); err != nil {
			return fail(err)
		}
		return response, nil
	}
	for chunk := make([]byte, 32<<10); ; {
		n, err := res.Body.Read(chunk)
		if n > 0 {
			timer.Stop()
			if err := stream(ctx, chunk[:n]); err != nil {
				return httpResponse{}, err
			}
			timer.Reset(timeout)
		}
		switch {
		case errors.Is(err, io.EOF):
			return response, nil
		case err != nil:
			return fail(err)
		}
	}
}

// fetchError says what went wrong with the host's name instead of the whole
// address, in which plugins may have to put a key.
func fetchError(req *http.Request, timeout time.Duration, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s took longer than %s to answer", req.URL.Host, timeout)
	}
	if wrapped, ok := errors.AsType[*url.Error](err); ok {
		err = wrapped.Err
	}
	return fmt.Errorf("the request to %s failed: %w", req.URL.Host, err)
}

// webAddress returns a web address in the form it can be sent in. As in a
// browser, a query may have spaces and any letters in it, so that a plugin
// can say "?city=" .. city.
func webAddress(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		shown, _, _ := strings.Cut(address, "?") // The rest may have a key in it.
		return "", fmt.Errorf("%q is not a web address, which starts with http:// or https://", shown)
	}
	var query strings.Builder
	for _, c := range []byte(u.RawQuery) {
		if c <= ' ' || c >= 0x7f {
			fmt.Fprintf(&query, "%%%02X", c)
		} else {
			query.WriteByte(c)
		}
	}
	u.RawQuery = query.String()
	return u.String(), nil
}
