package otelinject

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile creates path (and its parent directories) with content.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestNodeOtelExtensionsRegisterPath(t *testing.T) {
	base := t.TempDir()
	if got := NodeOtelExtensionsRegisterPath(base); got != "" {
		t.Fatalf("not installed: got %q, want empty", got)
	}

	want := filepath.Join(base, "node_modules", "@middleware.io", "otel-extensions", "build", "register.js")
	writeFile(t, want, "")
	if got := NodeOtelExtensionsRegisterPath(base); got != want {
		t.Fatalf("installed: got %q, want %q", got, want)
	}
}

func TestValidateNodeAgent_OtelExtensions(t *testing.T) {
	base := t.TempDir()
	nm := filepath.Join(base, "node_modules")
	writeFile(t, filepath.Join(nm, "@opentelemetry", "auto-instrumentations-node", "build", "src", "register.js"), "")
	writeFile(t, filepath.Join(nm, "@opentelemetry", "auto-instrumentations-node", "package.json"), `{"version":"0.77.0"}`)

	status := ValidateNodeAgent(base)
	if status.OtelExtensionsFound || status.OtelExtensionsVersion != "" {
		t.Errorf("without otel-extensions: found=%v version=%q", status.OtelExtensionsFound, status.OtelExtensionsVersion)
	}
	for _, e := range status.Errors {
		if strings.Contains(e, "otel-extensions") {
			t.Errorf("missing otel-extensions must not be an error: %q", e)
		}
	}

	ext := filepath.Join(nm, "@middleware.io", "otel-extensions")
	writeFile(t, filepath.Join(ext, "build", "register.js"), "")
	writeFile(t, filepath.Join(ext, "package.json"), `{"version":"0.6.0"}`)

	status = ValidateNodeAgent(base)
	if !status.OtelExtensionsFound || status.OtelExtensionsVersion != "0.6.0" {
		t.Errorf("with otel-extensions: found=%v version=%q", status.OtelExtensionsFound, status.OtelExtensionsVersion)
	}
}

func TestNodeDropInContent(t *testing.T) {
	d := &SystemdDropin{LdPreload: DefaultLibOtelInjectorPath, ServiceName: "api"}
	const key = "NODEJS_AUTO_INSTRUMENTATION_AGENT_PATH"

	without := d.nodeDropInContent("")
	if strings.Contains(without, key) {
		t.Errorf("without a register path the drop-in must not set %s:\n%s", key, without)
	}
	if without != d.javaDropInContent() {
		t.Errorf("without a register path the Node drop-in should match the Java one:\n%s", without)
	}

	path := "/usr/lib/opentelemetry/nodejs/node_modules/@middleware.io/otel-extensions/build/register.js"
	with := d.nodeDropInContent(path)
	if !strings.HasPrefix(with, "[Service]\n") {
		t.Errorf("drop-in must start with [Service]:\n%s", with)
	}
	for _, want := range []string{
		`Environment="LD_PRELOAD=/usr/lib/opentelemetry/libotelinject.so"`,
		`Environment="OTEL_SERVICE_NAME=api"`,
		`Environment="` + key + `=` + path + `"`,
	} {
		if !strings.Contains(with, want) {
			t.Errorf("drop-in missing %q:\n%s", want, with)
		}
	}
}

func TestValidateDropInValue(t *testing.T) {
	if err := validateDropInValue("NodeAgentPath", "/opt/a b/register.js"); err != nil {
		t.Errorf("plain path rejected: %v", err)
	}
	for _, bad := range []string{"/a\nb", "/a\rb", `/a"b`} {
		if err := validateDropInValue("NodeAgentPath", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
