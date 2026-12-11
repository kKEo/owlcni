package cni

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// call is the outcome of one plugin run in a test.
type call struct {
	stdout string
	exit   int
	record CallRecord
}

// runPlugin runs the plugin the way a runtime does: verb and parameters in
// the environment, config on stdin. It returns stdout, the exit code and the
// line the call added to the call log.
func runPlugin(t *testing.T, verb, stdin string) call {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "calls.jsonl")

	t.Setenv("CNI_COMMAND", verb)
	t.Setenv("CNI_CONTAINERID", "abc123")
	t.Setenv("CNI_NETNS", "/var/run/netns/test")
	t.Setenv("CNI_IFNAME", "eth0")
	t.Setenv("CNI_ARGS", "K8S_POD_NAMESPACE=default;K8S_POD_NAME=web-1")
	t.Setenv("CNI_PATH", "/opt/cni/bin")
	t.Setenv(CallLogEnv, logPath)

	inPath := filepath.Join(dir, "stdin")
	if err := os.WriteFile(inPath, []byte(stdin), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "stdout")
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}

	realIn, realOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, out
	exit := Run("CNI plugin owlcni test")
	os.Stdin, os.Stdout = realIn, realOut
	_ = in.Close()
	_ = out.Close()

	stdout, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	c := call{stdout: string(stdout), exit: exit}

	f, err := os.Open(logPath)
	if err != nil {
		t.Fatalf("call log was not written: %v", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	lines := 0
	for sc.Scan() {
		lines++
		if err := json.Unmarshal(sc.Bytes(), &c.record); err != nil {
			t.Fatalf("call log line is not JSON: %v", err)
		}
	}
	if lines != 1 {
		t.Fatalf("call log has %d lines, want 1", lines)
	}
	return c
}

func conf(cniVersion string) string {
	return `{"cniVersion":"` + cniVersion + `","name":"owlcni","type":"owlcni"}`
}

func TestVersion(t *testing.T) {
	c := runPlugin(t, "VERSION", `{"cniVersion":"1.1.0"}`)
	if c.exit != 0 {
		t.Fatalf("exit = %d, stdout = %s", c.exit, c.stdout)
	}
	var got struct {
		CNIVersion        string   `json:"cniVersion"`
		SupportedVersions []string `json:"supportedVersions"`
	}
	if err := json.Unmarshal([]byte(c.stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, c.stdout)
	}
	if strings.Join(got.SupportedVersions, ",") != strings.Join(SupportedVersions, ",") {
		t.Fatalf("supportedVersions = %v, want %v", got.SupportedVersions, SupportedVersions)
	}
}

func TestAddEchoesTheInputVersion(t *testing.T) {
	for _, v := range SupportedVersions {
		t.Run(v, func(t *testing.T) {
			c := runPlugin(t, "ADD", conf(v))
			if c.exit != 0 {
				t.Fatalf("exit = %d, stdout = %s", c.exit, c.stdout)
			}
			var got struct {
				CNIVersion string `json:"cniVersion"`
				Interfaces []struct {
					Name    string `json:"name"`
					Sandbox string `json:"sandbox"`
				} `json:"interfaces"`
				IPs []struct {
					Address   string `json:"address"`
					Gateway   string `json:"gateway"`
					Interface *int   `json:"interface"`
				} `json:"ips"`
			}
			if err := json.Unmarshal([]byte(c.stdout), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v\n%s", err, c.stdout)
			}
			if got.CNIVersion != v {
				t.Errorf("cniVersion = %q, want %q", got.CNIVersion, v)
			}
			if len(got.Interfaces) != 1 || got.Interfaces[0].Name != "eth0" ||
				got.Interfaces[0].Sandbox != "/var/run/netns/test" {
				t.Errorf("interfaces = %+v", got.Interfaces)
			}
			if len(got.IPs) != 1 || got.IPs[0].Address != FixedAddress ||
				got.IPs[0].Gateway != FixedGateway || got.IPs[0].Interface == nil || *got.IPs[0].Interface != 0 {
				t.Errorf("ips = %+v", got.IPs)
			}
		})
	}
}

func TestVerbsThatAnswerNothing(t *testing.T) {
	for _, verb := range []string{"DEL", "CHECK", "GC", "STATUS"} {
		t.Run(verb, func(t *testing.T) {
			c := runPlugin(t, verb, conf("1.1.0"))
			if c.exit != 0 || strings.TrimSpace(c.stdout) != "" {
				t.Fatalf("exit = %d, stdout = %q; want 0 and no output", c.exit, c.stdout)
			}
		})
	}
}

func TestCallLogHoldsTheConversation(t *testing.T) {
	c := runPlugin(t, "ADD", conf("1.1.0"))
	r := c.record
	if r.Verb != "ADD" || r.ExitCode != 0 {
		t.Errorf("verb = %q, exit_code = %d", r.Verb, r.ExitCode)
	}
	if r.Env["CNI_CONTAINERID"] != "abc123" || r.Env["CNI_IFNAME"] != "eth0" {
		t.Errorf("env = %v", r.Env)
	}
	if _, ok := r.Env[CallLogEnv]; ok {
		t.Errorf("env holds %s, want only CNI_* variables", CallLogEnv)
	}
	var in, out map[string]any
	if err := json.Unmarshal(r.Stdin, &in); err != nil || in["name"] != "owlcni" {
		t.Errorf("stdin = %s (%v)", r.Stdin, err)
	}
	if err := json.Unmarshal(r.Stdout, &out); err != nil || out["cniVersion"] != "1.1.0" {
		t.Errorf("stdout = %s (%v)", r.Stdout, err)
	}
}

func TestErrorsAreJSONOnStdout(t *testing.T) {
	tests := []struct {
		name, stdin string
		code        float64
	}{
		{"not JSON", `{"cniVersion":`, 6},
		{"no network name", `{"cniVersion":"1.1.0","type":"owlcni"}`, 7},
		{"version too new", `{"cniVersion":"9.9.9","name":"owlcni","type":"owlcni"}`, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := runPlugin(t, "ADD", tt.stdin)
			if c.exit == 0 {
				t.Fatalf("exit = 0, want a failure")
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(c.stdout), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v\n%s", err, c.stdout)
			}
			if got["code"] != tt.code {
				t.Errorf("code = %v, want %v (%s)", got["code"], tt.code, c.stdout)
			}
			if c.record.ExitCode != 1 {
				t.Errorf("logged exit_code = %d, want 1", c.record.ExitCode)
			}
		})
	}
}

func TestParseConfig(t *testing.T) {
	if _, err := ParseConfig([]byte(`nope`)); err == nil || err.Code != 6 {
		t.Errorf("broken JSON: err = %v, want code 6", err)
	}
	if _, err := ParseConfig([]byte(conf("0.3.1"))); err == nil || err.Code != 7 {
		t.Errorf("unsupported version: err = %v, want code 7", err)
	}
	c, err := ParseConfig([]byte(`{"cniVersion":"1.1.0","name":"owlcni","type":"owlcni","logFile":"/tmp/x"}`))
	if err != nil || c.LogFile != "/tmp/x" || c.Name != "owlcni" {
		t.Errorf("valid config: conf = %+v, err = %v", c, err)
	}
}
