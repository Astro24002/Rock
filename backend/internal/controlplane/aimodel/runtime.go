package aimodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const RuntimeDirectory = "/run/rock-model"

type RuntimeInput struct {
	Configuration Configuration `json:"configuration"`
	Secret        []byte        `json:"secret"`
}

func InstallRuntimeInput() error {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10+1))
	defer clear(data)
	if err != nil || len(data) > 64<<10 {
		return Fail("MODEL_CONFIGURATION_FAILED")
	}
	var input RuntimeInput
	if json.Unmarshal(data, &input) != nil || len(input.Secret) == 0 || input.Configuration.Binding.Validate() != nil {
		return Fail("MODEL_CONFIGURATION_INVALID")
	}
	defer clear(input.Secret)
	name := RuntimeDirectory + "/config-" + uuid.NewString()
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return Fail("MODEL_CONFIGURATION_FAILED")
	}
	defer os.Remove(name)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return Fail("MODEL_CONFIGURATION_FAILED")
	}
	if f.Close() != nil || os.Rename(name, RuntimeDirectory+"/config") != nil {
		return Fail("MODEL_CONFIGURATION_FAILED")
	}
	return nil
}

func ReadRuntimeInput() (in RuntimeInput, err error) {
	f, err := os.Open(RuntimeDirectory + "/config")
	if err != nil {
		return in, Fail("MODEL_CONFIGURATION_UNAVAILABLE")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	defer clear(data)
	if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &in) != nil || len(in.Secret) == 0 || in.Configuration.Binding.Validate() != nil {
		return RuntimeInput{}, Fail("MODEL_CONFIGURATION_INVALID")
	}
	return
}
func ToolBinary(tool string) string {
	if tool == "claude_code" {
		return "claude"
	}
	return "codex"
}
func CheckTool(ctx context.Context, b Binding) error {
	run, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, ToolBinary(b.Tool), "--version")
	var output limitedOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return Fail("MODEL_CLI_UNAVAILABLE")
	}
	version := regexp.MustCompile(`\b[0-9]+\.[0-9]+\.[0-9]+(?:[-+][a-zA-Z0-9.+-]+)?\b`).FindString(output.String())
	if version != b.ToolVersion {
		return Fail("MODEL_CLI_VERSION_MISMATCH")
	}
	return nil
}

type limitedOutput struct{ strings.Builder }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4096 {
		return 0, errors.New("output limit")
	}
	return b.Builder.Write(p)
}
func LaunchArguments(c Configuration, args []string) (binary string, argv, env []string, err error) {
	if c.Binding.Validate() != nil || !Compatible(c.Binding.Tool, c.Provider.Protocol) || !ValidProtocol(c.Provider.Protocol, c.Provider.AuthMode) {
		return "", nil, nil, Fail("MODEL_CONFIGURATION_INVALID")
	}
	binary = ToolBinary(c.Binding.Tool)
	// CLI settings from the caller must not silently override a platform binding.
	for _, arg := range args {
		if strings.HasPrefix(arg, "--model") || strings.HasPrefix(arg, "--config") || strings.HasPrefix(arg, "--settings") || strings.HasPrefix(arg, "--profile") || strings.HasPrefix(arg, "-m") || strings.HasPrefix(arg, "-c") || strings.HasPrefix(arg, "-p") && binary == "codex" {
			return "", nil, nil, Fail("MODEL_OVERRIDE_NOT_ALLOWED")
		}
	}
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		if strings.HasPrefix(key, "ANTHROPIC_") || key == "CLAUDE_CODE_OAUTH_TOKEN" || key == "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR" || key == "OPENAI_API_KEY" || key == "OPENAI_BASE_URL" || key == "ROCK_MODEL_API_KEY" {
			continue
		}
		env = append(env, v)
	}
	if binary == "codex" {
		argv = []string{binary, "-c", "model_provider=\"rock\"", "-c", "model=" + strconv.Quote(c.Binding.Model), "-c", "model_providers.rock.name=\"Rock\"", "-c", "model_providers.rock.base_url=" + strconv.Quote(c.Provider.Endpoint), "-c", "model_providers.rock.env_key=\"ROCK_MODEL_API_KEY\"", "-c", "model_providers.rock.wire_api=\"responses\"", "-c", "model_providers.rock.requires_openai_auth=false", "-c", "model_providers.rock.supports_websockets=false"}
	} else {
		argv = []string{binary, "--model", c.Binding.Model}
		env = append(env, "ANTHROPIC_BASE_URL="+c.Provider.Endpoint, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	}
	argv = append(argv, args...)
	return
}
func RunCLI(ctx context.Context, args []string) error {
	in, err := ReadRuntimeInput()
	if err != nil {
		return err
	}
	defer clear(in.Secret)
	if err = CheckTool(ctx, in.Configuration.Binding); err != nil {
		return err
	}
	binary, argv, env, err := LaunchArguments(in.Configuration, args)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return Fail("MODEL_CLI_UNAVAILABLE")
	}
	key := "ROCK_MODEL_API_KEY"
	if binary == "claude" {
		key = "ANTHROPIC_API_KEY"
		if in.Configuration.Provider.AuthMode == "bearer" {
			key = "ANTHROPIC_AUTH_TOKEN"
		}
	}
	env = append(env, key+"="+string(in.Secret))
	return syscall.Exec(path, argv, env)
}

func CheckCLI(ctx context.Context, in RuntimeInput) error {
	args := []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "Reply exactly ROCK_MODEL_OK. Do not use tools."}
	if in.Configuration.Binding.Tool == "claude_code" {
		args = []string{"-p", "Reply exactly ROCK_MODEL_OK. Do not use tools.", "--output-format", "stream-json", "--verbose", "--max-turns", "1", "--tools", ""}
	}
	binary, argv, env, err := LaunchArguments(in.Configuration, args)
	if err != nil {
		return err
	}
	key := "ROCK_MODEL_API_KEY"
	if binary == "claude" {
		key = "ANTHROPIC_API_KEY"
		if in.Configuration.Provider.AuthMode == "bearer" {
			key = "ANTHROPIC_AUTH_TOKEN"
		}
	}
	env = append(env, key+"="+string(in.Secret))
	run, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(run, binary, argv[1:]...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = env
	var output cliOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return Fail("MODEL_CLI_REQUEST_FAILED")
	}
	success := false
	for _, line := range strings.Split(output.String(), "\n") {
		var event struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			IsError bool   `json:"is_error"`
		}
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		if binary == "codex" && event.Type == "turn.completed" || binary == "claude" && event.Type == "result" && event.Subtype == "success" && !event.IsError {
			success = true
		}
	}
	if !success || !strings.Contains(output.String(), "ROCK_MODEL_OK") {
		return Fail("MODEL_CLI_RESPONSE_INVALID")
	}
	return nil
}

type cliOutput struct{ strings.Builder }

func (b *cliOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 512<<10 {
		return 0, errors.New("output limit")
	}
	return b.Builder.Write(p)
}
func Probe(ctx context.Context) int {
	in, err := ReadRuntimeInput()
	if err != nil {
		return writeProbeResult(Result{}, err)
	}
	defer clear(in.Secret)
	var result Result
	if err = CheckTool(ctx, in.Configuration.Binding); err == nil {
		result, err = ProtocolCheck(ctx, in.Configuration, in.Secret, nil)
		if err == nil {
			err = CheckCLI(ctx, in)
			result.CLIReady = err == nil
		}
	}
	return writeProbeResult(result, err)
}
func writeProbeResult(result Result, err error) int {
	code := ""
	if err != nil {
		var f *Failure
		if errors.As(err, &f) {
			code = f.Code
		} else {
			code = "MODEL_CHECK_FAILED"
		}
	}
	data, _ := json.Marshal(struct {
		Result    Result `json:"result"`
		ErrorCode string `json:"error_code"`
	}{result, code})
	if os.WriteFile(RuntimeDirectory+"/result.json", data, 0600) != nil {
		return 1
	}
	return 0
}
func PrintRuntimeError(err error) {
	var f *Failure
	if errors.As(err, &f) {
		fmt.Fprintln(os.Stderr, f.Code)
	} else {
		fmt.Fprintln(os.Stderr, "MODEL_LAUNCH_FAILED")
	}
}
