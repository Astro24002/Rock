package aimodel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProtocolCheck does not return remote bodies or transport errors: both may
// contain credentials supplied by an untrusted gateway.
func ProtocolCheck(ctx context.Context, c Configuration, secret []byte, client *http.Client) (r Result, err error) {
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	clone := *client
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &clone
	endpoint, e := url.Parse(c.Provider.Endpoint)
	if e != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || !Compatible(c.Binding.Tool, c.Provider.Protocol) || !ValidProtocol(c.Provider.Protocol, c.Provider.AuthMode) {
		return r, Fail("MODEL_CONFIGURATION_INVALID")
	}
	path := "/responses"
	if c.Provider.Protocol == "anthropic_messages" {
		path = "/v1/messages"
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + path
	request := func(body any, stream bool) (*http.Response, error) {
		data, e := json.Marshal(body)
		if e != nil {
			return nil, Fail("MODEL_PROTOCOL_INVALID")
		}
		req, e := http.NewRequestWithContext(ctx, "POST", endpoint.String(), bytes.NewReader(data))
		if e != nil {
			return nil, Fail("MODEL_PROTOCOL_INVALID")
		}
		req.Header.Set("Content-Type", "application/json")
		if stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if c.Provider.AuthMode == "api_key" {
			req.Header.Set("x-api-key", string(secret))
		} else {
			req.Header.Set("Authorization", "Bearer "+string(secret))
		}
		if c.Provider.Protocol == "anthropic_messages" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		resp, e := client.Do(req)
		if e != nil {
			return nil, Fail("MODEL_ENDPOINT_UNAVAILABLE")
		}
		return resp, nil
	}
	decode := func(resp *http.Response) (map[string]any, error) {
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp.StatusCode == 401 || resp.StatusCode == 403 {
				return nil, Fail("MODEL_AUTHENTICATION_FAILED")
			}
			return nil, Fail("MODEL_REQUEST_REJECTED")
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
		if e != nil || len(data) > 2<<20 {
			return nil, Fail("MODEL_RESPONSE_INVALID")
		}
		var v map[string]any
		if json.Unmarshal(data, &v) != nil || v["error"] != nil {
			return nil, Fail("MODEL_RESPONSE_INVALID")
		}
		return v, nil
	}
	model := c.Binding.Model
	body := map[string]any{"model": model, "input": "Reply OK.", "max_output_tokens": 128, "store": false}
	if c.Provider.Protocol == "anthropic_messages" {
		body = map[string]any{"model": model, "max_tokens": 128, "messages": []any{map[string]any{"role": "user", "content": "Reply OK."}}}
	}
	resp, e := request(body, false)
	if e != nil {
		return r, e
	}
	v, e := decode(resp)
	if e != nil {
		return r, e
	}
	if !validCompletion(v, c.Provider.Protocol) {
		return r, Fail("MODEL_RESPONSE_INVALID")
	}
	r.Authentication = true
	schema := map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string", "enum": []string{"rock_probe"}}}, "required": []string{"value"}, "additionalProperties": false}
	prompt := "Call rock_echo with value rock_probe."
	if c.Provider.Protocol == "openai_responses" {
		body["input"] = prompt
		body["tools"] = []any{map[string]any{"type": "function", "name": "rock_echo", "description": "Echo a harmless probe token.", "parameters": schema, "strict": true}}
		body["tool_choice"] = map[string]any{"type": "function", "name": "rock_echo"}
	} else {
		body["messages"] = []any{map[string]any{"role": "user", "content": prompt}}
		body["tools"] = []any{map[string]any{"name": "rock_echo", "description": "Echo a harmless probe token.", "input_schema": schema}}
		body["tool_choice"] = map[string]any{"type": "tool", "name": "rock_echo"}
	}
	body["stream"] = true
	resp, e = request(body, true)
	if e != nil {
		return r, e
	}
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		return r, Fail("MODEL_STREAM_INVALID")
	}
	callID, args, complete, e := readToolStream(resp.Body, c.Provider.Protocol)
	resp.Body.Close()
	if e != nil || !complete {
		return r, Fail("MODEL_STREAM_INVALID")
	}
	r.Streaming = true
	var argument struct {
		Value string `json:"value"`
	}
	if callID == "" || json.Unmarshal([]byte(args), &argument) != nil || argument.Value != "rock_probe" {
		return r, Fail("MODEL_TOOL_CALL_INVALID")
	}
	delete(body, "stream")
	delete(body, "tool_choice")
	delete(body, "tools")
	if c.Provider.Protocol == "openai_responses" {
		body["input"] = []any{map[string]any{"role": "user", "content": prompt}, map[string]any{"type": "function_call", "call_id": callID, "name": "rock_echo", "arguments": args}, map[string]any{"type": "function_call_output", "call_id": callID, "output": "rock_probe"}}
	} else {
		body["messages"] = []any{map[string]any{"role": "user", "content": prompt}, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": callID, "name": "rock_echo", "input": map[string]string{"value": "rock_probe"}}}}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": callID, "content": "rock_probe"}}}}
	}
	resp, e = request(body, false)
	if e != nil {
		return r, e
	}
	v, e = decode(resp)
	if e != nil {
		return r, e
	}
	if !validCompletion(v, c.Provider.Protocol) {
		return r, Fail("MODEL_TOOL_RESULT_INVALID")
	}
	r.ToolCall = true
	resp, e = request(map[string]any{}, false)
	if e != nil {
		return r, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 && resp.StatusCode != 422 {
		return r, Fail("MODEL_ERROR_HANDLING_INVALID")
	}
	r.ErrorHandling = true
	return r, nil
}
func validCompletion(v map[string]any, protocol string) bool {
	key := "output"
	if protocol == "anthropic_messages" {
		key = "content"
	}
	items, ok := v[key].([]any)
	if !ok || len(items) == 0 {
		return false
	}
	return true
}
func readToolStream(reader io.Reader, protocol string) (callID, args string, complete bool, err error) {
	scan := bufio.NewScanner(io.LimitReader(reader, 2<<20+1))
	scan.Buffer(make([]byte, 4096), 256<<10)
	var eventData strings.Builder
	var total int
	handle := func() error {
		data := eventData.String()
		eventData.Reset()
		if data == "" || data == "[DONE]" {
			return nil
		}
		var v map[string]json.RawMessage
		if json.Unmarshal([]byte(data), &v) != nil {
			return Fail("MODEL_STREAM_INVALID")
		}
		var kind string
		_ = json.Unmarshal(v["type"], &kind)
		if kind == "error" || kind == "response.failed" || kind == "response.incomplete" {
			return Fail("MODEL_STREAM_INVALID")
		}
		if protocol == "openai_responses" {
			if kind == "response.output_item.done" {
				var item struct{ Type, Name, CallID, Arguments string }
				var raw struct {
					Type      string `json:"type"`
					Name      string `json:"name"`
					CallID    string `json:"call_id"`
					Arguments string `json:"arguments"`
				}
				if json.Unmarshal(v["item"], &raw) != nil {
					return Fail("MODEL_STREAM_INVALID")
				}
				item.Type, item.Name, item.CallID, item.Arguments = raw.Type, raw.Name, raw.CallID, raw.Arguments
				if item.Type == "function_call" && item.Name == "rock_echo" {
					callID, args = item.CallID, item.Arguments
				}
			}
			if kind == "response.completed" {
				complete = true
			}
		} else {
			if kind == "content_block_start" {
				var b struct {
					Type, Name, ID string
					Input          json.RawMessage
				}
				if json.Unmarshal(v["content_block"], &b) != nil {
					return Fail("MODEL_STREAM_INVALID")
				}
				if b.Type == "tool_use" && b.Name == "rock_echo" {
					callID = b.ID
					args = ""
					if string(b.Input) != "{}" && len(b.Input) > 0 {
						args = string(b.Input)
					}
				}
			}
			if kind == "content_block_delta" && callID != "" {
				var d struct {
					Type string `json:"type"`
					JSON string `json:"partial_json"`
				}
				_ = json.Unmarshal(v["delta"], &d)
				if d.Type == "input_json_delta" {
					args += d.JSON
				}
			}
			if kind == "message_stop" {
				complete = true
			}
		}
		return nil
	}
	for scan.Scan() {
		line := scan.Text()
		total += len(line) + 1
		if total > 2<<20 {
			return "", "", false, Fail("MODEL_STREAM_INVALID")
		}
		if line == "" {
			if err = handle(); err != nil {
				return
			}
		} else if strings.HasPrefix(line, "data:") {
			if eventData.Len() > 0 {
				eventData.WriteByte('\n')
			}
			eventData.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if scan.Err() != nil {
		return "", "", false, Fail("MODEL_STREAM_INVALID")
	}
	if err = handle(); err != nil {
		return
	}
	return
}
