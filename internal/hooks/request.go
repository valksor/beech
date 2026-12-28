package hooks

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/launch"
)

// responseLimit is the most that is read of the answer to a request.
const responseLimit = 1 << 20

// headerVariable is how a header names a variable.
var headerVariable = regexp.MustCompile(`\$(?:\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*)`)

// send sends the event to the address of the hook and reads the answer. No error quotes the address or the answer.
func (r *runner) send(j job, input []byte) (result answer, err error) {
	h := j.hook
	sender, err := r.sender(h)
	if err != nil {
		return answer{}, err
	}
	if err := r.programs(h, sender.Env); err != nil {
		return answer{}, err
	}
	limit := timeout(r.event.name, h.Timeout)
	ctx, cancel := context.WithTimeout(r.ending, limit)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(input))
	if err != nil {
		return answer{}, errors.New("its address cannot be read")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "beech")
	var missing []string
	for name, text := range h.Headers {
		filled, without := fillHeader(text, h.Variables, sender.Env)
		missing = append(missing, without...)
		request.Header.Set(name, filled)
	}
	// Also a request that fails says which hosts it could not reach.
	defer func() { result.refused = sender.Refused() }()
	status, body, err := post(sender, request)
	if err != nil {
		return answer{}, cmp.Or(r.ended(ctx, limit), err)
	}
	if status < 200 || status > 299 {
		text := fmt.Sprintf("the answer has the status %d", status)
		if len(missing) > 0 {
			slices.Sort(missing)
			text += ", and these variables have no value: " + strings.Join(slices.Compact(missing), ", ")
		}
		return answer{}, errors.New(text)
	}
	text := strings.TrimSpace(string(body))
	if text != "" && (!strings.HasPrefix(text, "{") || !strings.HasSuffix(text, "}")) {
		return answer{}, errOutput
	}
	if result, err = readAnswer(r.event.name, 0, text, "", true); err == nil && !sender.Decides {
		err = undecided(&result)
	}
	return result, err
}

func (r *runner) sender(h *found) (launch.Sender, error) {
	if h.project {
		return launch.PrepareProjectSender(r.project, r.request.Env)
	}
	return launch.PrepareSender(r.ending, r.project, r.request.Env, r.confined(h))
}

// post sends the request once. It follows no redirect, which would send the event to an address that nobody approved.
func post(sender launch.Sender, request *http.Request) (status int, body []byte, err error) {
	transport := &http.Transport{DialContext: sender.Dial, DisableKeepAlives: true, ForceAttemptHTTP2: true}
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, errors.New("its address cannot be reached")
	}
	defer func() { _ = response.Body.Close() }() // reason: the answer was read, or the hook has failed already
	body, err = io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	switch {
	case err != nil:
		return 0, nil, errors.New("its answer ended too early")
	case len(body) > responseLimit:
		return 0, nil, errors.New("its answer is over the limit of 1 MB")
	}
	return response.StatusCode, body, nil
}

// fillHeader fills in the variables that the hook lists. Each other one is empty, as in Claude Code. missing are the
// listed ones without a value.
func fillHeader(text string, listed, env []string) (filled string, missing []string) {
	filled = headerVariable.ReplaceAllStringFunc(text, func(found string) string {
		name := strings.Trim(found, "${}")
		if !slices.Contains(listed, name) {
			return ""
		}
		content := value(env, name)
		if content == "" {
			missing = append(missing, name)
		}
		return content
	})
	return filled, missing
}
