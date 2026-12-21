package aimodel

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fixtureConfiguration(protocol string) Configuration {
	tool, auth := "codex", "bearer"
	if protocol == "anthropic_messages" {
		tool, auth = "claude_code", "api_key"
	}
	return Configuration{Provider: Provider{Protocol: protocol, AuthMode: auth}, Binding: Binding{ID: uuid.New(), ProviderID: uuid.New(), EnvironmentVersionID: uuid.New(), Name: "test", Tool: tool, ToolVersion: "1.2.3", Model: "test-model"}}
}
func TestProtocolCheckRequiresStreamToolRoundTripAndErrorContract(t *testing.T) {
	for _, protocol := range []string{"openai_responses", "anthropic_messages"} {
		t.Run(protocol, func(t *testing.T) {
			count := 0
			c := fixtureConfiguration(protocol)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				if protocol == "openai_responses" {
					require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
					require.Equal(t, "/v1/responses", r.URL.Path)
				} else {
					require.Equal(t, "test-key", r.Header.Get("x-api-key"))
					require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
					require.Equal(t, "/v1/messages", r.URL.Path)
				}
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				if len(body) == 0 {
					w.WriteHeader(400)
					return
				}
				if body["stream"] == true {
					w.Header().Set("Content-Type", "text/event-stream")
					if protocol == "openai_responses" {
						fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"name\":\"rock_echo\",\"call_id\":\"call_1\",\"arguments\":\"{\\\"value\\\":\\\"rock_probe\\\"}\"}}\n\ndata: {\"type\":\"response.completed\"}\n\n")
					} else {
						fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"tool_use\",\"id\":\"call_1\",\"name\":\"rock_echo\",\"input\":{}}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"value\\\":\\\"rock_probe\\\"}\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
					}
					return
				}
				if count == 3 {
					raw, _ := json.Marshal(body)
					require.Contains(t, string(raw), "rock_probe")
					if protocol == "openai_responses" {
						require.Contains(t, string(raw), "function_call_output")
					} else {
						require.Contains(t, string(raw), "tool_result")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if protocol == "openai_responses" {
					fmt.Fprint(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`)
				} else {
					fmt.Fprint(w, `{"content":[{"type":"text","text":"OK"}]}`)
				}
			}))
			defer server.Close()
			c.Provider.Endpoint = server.URL
			if protocol == "openai_responses" {
				c.Provider.Endpoint += "/v1"
			}
			result, err := ProtocolCheck(context.Background(), c, []byte("test-key"), server.Client())
			require.NoError(t, err)
			require.True(t, result.Authentication && result.Streaming && result.ToolCall && result.ErrorHandling)
			require.False(t, result.CLIReady)
			require.Equal(t, 4, count)
		})
	}
}
func TestProtocolErrorsNeverExposeProviderBodyOrFollowRedirects(t *testing.T) {
	for _, status := range []int{401, 403, 429, 500, 302, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			const secret = "provider-secret-canary"
			followed := false
			target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed = true }))
			defer target.Close()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target.URL)
				w.WriteHeader(status)
				fmt.Fprint(w, secret)
			}))
			defer server.Close()
			c := fixtureConfiguration("openai_responses")
			c.Provider.Endpoint = server.URL
			_, err := ProtocolCheck(context.Background(), c, []byte(secret), server.Client())
			require.Error(t, err)
			require.NotContains(t, err.Error(), secret)
			require.False(t, followed)
		})
	}
}
func TestStreamParserRejectsMissingTerminationAndInvalidToolArguments(t *testing.T) {
	_, _, complete, err := readToolStream(strings.NewReader("data: {\"type\":\"response.output_item.done\"}\n\n"), "openai_responses")
	require.Error(t, err)
	require.False(t, complete)
	_, _, complete, err = readToolStream(strings.NewReader("data: {\"type\":\"response.failed\",\"error\":\"secret\"}\n\n"), "openai_responses")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	require.False(t, complete)
	require.Equal(t, "MODEL_CHECK_FAILED", Fail("untrusted-secret-response").Error())
}
func TestLauncherPinsProviderAndRemovesInheritedAuthentication(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "old-key")
	t.Setenv("OPENAI_API_KEY", "old-key")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "old-key")
	for _, protocol := range []string{"openai_responses", "anthropic_messages"} {
		c := fixtureConfiguration(protocol)
		c.Provider.Endpoint = "https://provider.example/v1"
		binary, args, env, err := LaunchArguments(c, nil)
		require.NoError(t, err)
		require.NotEmpty(t, binary)
		require.NotContains(t, strings.Join(env, "\n"), "old-key")
		require.NotContains(t, strings.Join(args, " "), "old-key")
		_, _, _, err = LaunchArguments(c, []string{"--model=override"})
		require.Error(t, err)
	}
}

func TestBindingRejectsUnboundedVersionInput(t *testing.T) {
	c := fixtureConfiguration("openai_responses")
	c.Binding.ToolVersion = strings.Repeat("1", 81) + ".2.3"
	require.Error(t, c.Binding.Validate())
}
