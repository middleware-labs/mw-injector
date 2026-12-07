// dropin.go creates and removes systemd drop-in configuration files that
// inject OTel environment variables (LD_PRELOAD, OTEL_SERVICE_NAME, etc.)
// into service units. Drop-in files are placed at:
//
//	/etc/systemd/system/{unit}.service.d/middleware-otel.conf
//
// After writing, systemd is reloaded and the service restarted.
package otelinject

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type SystemdDropin struct {
	LdPreload   string `json:"LD_PRELOAD"`
	ServiceName string `json:"OTEL_SERVICE_NAME"`
}

func NewSystemdDropin(cleanName string) (*SystemdDropin, error) {
	// Normalize: strip .service suffix so path building is consistent
	// regardless of whether callers pass "flask-app" or "flask-app.service"
	unitName := strings.TrimSuffix(cleanName, ".service")

	return &SystemdDropin{
		LdPreload:   DefaultLibOtelInjectorPath,
		ServiceName: unitName,
	}, nil
}

// commonDropInEnv is the environment every LD_PRELOAD drop-in sets.
func (d *SystemdDropin) commonDropInEnv() string {
	return fmt.Sprintf(`Environment="LD_PRELOAD=%s"
Environment="OTEL_SERVICE_NAME=%s"
Environment="OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:9319"
Environment="OTEL_EXPORTER_OTLP_PROTOCOL=grpc"
`,
		shellescape(d.LdPreload),
		shellescape(d.ServiceName),
	)
}

// javaDropInContent is the drop-in for Java: the common environment only.
func (d *SystemdDropin) javaDropInContent() string {
	return "[Service]\n" + d.commonDropInEnv()
}

// nodeDropInContent is the drop-in for Node.js. When nodeAgentPath is set, it
// overrides the injector's nodejs_auto_instrumentation_agent_path, so the
// injector adds `--require <nodeAgentPath>` to NODE_OPTIONS instead of the
// path from /etc/opentelemetry/injector/conf.d/nodejs.conf.
func (d *SystemdDropin) nodeDropInContent(nodeAgentPath string) string {
	content := "[Service]\n" + d.commonDropInEnv()
	if nodeAgentPath != "" {
		content += fmt.Sprintf("Environment=\"NODEJS_AUTO_INSTRUMENTATION_AGENT_PATH=%s\"\n",
			shellescape(nodeAgentPath))
	}
	return content
}

// pythonDropInContent is the drop-in for Python, which uses HTTP exporters.
func (d *SystemdDropin) pythonDropInContent() string {
	return fmt.Sprintf(`[Service]
Environment="LD_PRELOAD=%s"
Environment="PYTHON_AUTO_INSTRUMENTATION_AGENT_PATH_PREFIX=%s"
Environment="OTEL_SERVICE_NAME=%s"
Environment="OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:9319"
Environment="OTEL_EXPORTER_OTLP_PROTOCOL=grpc"
Environment="OTEL_TRACES_EXPORTER=otlp_proto_http"
Environment="OTEL_METRICS_EXPORTER=otlp_proto_http"
Environment="OTEL_LOGS_EXPORTER=otlp_proto_http"
`,
		shellescape(d.LdPreload),
		shellescape(DefaultPythonAgentBasePath),
		shellescape(d.ServiceName),
	)
}

// applySystemdDropIn writes the Java drop-in and restarts the unit.
func (d *SystemdDropin) applySystemdDropIn() error {
	if err := d.validate(); err != nil {
		return fmt.Errorf("invalid drop-in config: %w", err)
	}
	return d.writeDropInAndRestart(d.javaDropInContent())
}

// applySystemdDropInNode writes the Node.js drop-in and restarts the unit.
// It loads the @middleware.io/otel-extensions register when that package is
// installed next to the Node.js agent, and the injector's default register
// otherwise.
func (d *SystemdDropin) applySystemdDropInNode() error {
	if err := d.validate(); err != nil {
		return fmt.Errorf("invalid drop-in config: %w", err)
	}
	nodeAgentPath := NodeOtelExtensionsRegisterPath(DefaultNodeAgentBasePath)
	if err := validateDropInValue("NodeAgentPath", nodeAgentPath); err != nil {
		return fmt.Errorf("invalid drop-in config: %w", err)
	}
	return d.writeDropInAndRestart(d.nodeDropInContent(nodeAgentPath))
}

// applySystemdDropInPython writes the Python drop-in and restarts the unit.
func (d *SystemdDropin) applySystemdDropInPython() error {
	if err := d.validate(); err != nil {
		return fmt.Errorf("invalid drop-in config: %w", err)
	}
	return d.writeDropInAndRestart(d.pythonDropInContent())
}

// writeDropInAndRestart writes content to the unit's middleware-otel.conf,
// reloads systemd and restarts the unit.
func (d *SystemdDropin) writeDropInAndRestart(content string) error {
	dropInDir := fmt.Sprintf("/etc/systemd/system/%s.service.d", d.ServiceName)
	if err := os.MkdirAll(dropInDir, 0755); err != nil {
		return fmt.Errorf("failed to create drop-in dir: %w", err)
	}

	filename := filepath.Join(dropInDir, "middleware-otel.conf")
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		return fmt.Errorf("failed to write drop-in file: %w", err)
	}

	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("daemon-reload failed: %s: %w", string(out), err)
	}

	if out, err := exec.Command("systemctl", "restart", "--no-block", d.ServiceName).CombinedOutput(); err != nil {
		return fmt.Errorf("service restart failed: %s: %w", string(out), err)
	}

	return nil
}

func (d *SystemdDropin) validate() error {
	blocked := []string{"user@", "session-", "init.scope", "dbus"}
	for _, prefix := range blocked {
		if strings.Contains(d.ServiceName, prefix) {
			return fmt.Errorf("refusing to instrument system service: %s", d.ServiceName)
		}
	}

	if err := validateDropInValue("ServiceName", d.ServiceName); err != nil {
		return err
	}
	return validateDropInValue("LdPreload", d.LdPreload)
}

// validateDropInValue rejects characters that would break out of an
// Environment="KEY=value" line.
func validateDropInValue(name, value string) error {
	for _, char := range []string{"\n", "\r", "\""} {
		if strings.Contains(value, char) {
			return fmt.Errorf("%s contains forbidden character: %q", name, char)
		}
	}
	return nil
}

func removeSystemdDropIn(serviceName string) error {
	serviceName = strings.TrimSuffix(serviceName, ".service")
	dropInDir := fmt.Sprintf("/etc/systemd/system/%s.service.d", serviceName)
	dropInPath := filepath.Join(dropInDir, "middleware-otel.conf")
	if _, err := os.Stat(dropInPath); os.IsNotExist(err) {
		return nil // already uninstrumented, nothing to do
	} else if err != nil {
		return fmt.Errorf("failed to stat drop-in for %s: %w", serviceName, err)
	}

	if err := os.Remove(dropInPath); err != nil {
		return fmt.Errorf("failed to remove drop-in file: %w", err)
	}

	// Remove directory if empty
	files, err := os.ReadDir(dropInDir)
	if err != nil {
		return fmt.Errorf("error in reading the dropin dir %v: %w", dropInDir, err)
	}
	if len(files) == 0 {
		err := os.Remove(dropInDir)
		if err != nil {
			return fmt.Errorf("error in removing the dropin directory: %w", err)
		}
	}

	// Reload and restart
	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("daemon-reload failed: %s: %w", string(out), err)
	}

	if out, err := exec.Command("systemctl", "restart", "--no-block", fmt.Sprintf("%s", serviceName)).CombinedOutput(); err != nil {
		return fmt.Errorf("service restart failed: %s: %w", string(out), err)
	}

	return nil
}

// Helper function for systemd environment escaping
func shellescape(s string) string {
	// Systemd expects values in the format: Environment="KEY=value"
	// We need to escape quotes and backslashes
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
