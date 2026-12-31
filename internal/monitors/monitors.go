package monitors

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/yowainwright/diu/internal/core"
)

type Monitor interface {
	Name() string
	Initialize(config *core.Config) error
	Start(ctx context.Context, eventChan chan<- *core.ExecutionRecord) error
	Stop() error
	//nolint:legibility // Existing monitor API.
	GetInstalledPackages() ([]*core.PackageInfo, error)
	ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error)
}

const metadataLimit = 1 << 20

func NewMonitor(tool string) (Monitor, error) {
	normalizedTool := core.NormalizeToolName(tool)
	switch normalizedTool {
	case core.ToolHomebrew:
		return NewHomebrewMonitor(), nil
	case core.ToolGo:
		return NewGoMonitor(), nil
	case core.ToolCargo:
		return NewCargoMonitor(), nil
	case core.ToolPipx, core.ToolKrew:
		return newIsolatedToolMonitor(normalizedTool), nil
	case core.ToolNPM, core.ToolPNPM, core.ToolBun:
		return newJavaScriptMonitor(normalizedTool), nil
	case core.ToolPip, core.ToolUV, core.ToolPoetry, core.ToolGem:
		return newPythonOrRubyMonitor(normalizedTool), nil
	default:
		return nil, fmt.Errorf("unsupported tool: %s", tool)
	}
}

func newIsolatedToolMonitor(tool string) Monitor {
	if tool == core.ToolKrew {
		return NewKrewMonitor()
	}
	return NewPipxMonitor()
}

func newJavaScriptMonitor(tool string) Monitor {
	switch tool {
	case core.ToolNPM:
		return NewNPMMonitor()
	case core.ToolPNPM:
		return NewPNPMMonitor()
	default:
		return NewBunMonitor()
	}
}

func newPythonOrRubyMonitor(tool string) Monitor {
	switch tool {
	case core.ToolGem:
		return NewRubyGemsMonitor()
	case core.ToolPip:
		return NewPipMonitor()
	case core.ToolUV:
		return NewUVMonitor()
	default:
		return NewPoetryMonitor()
	}
}

type BaseMonitor struct {
	name   string
	config *core.Config
	ctx    context.Context
	cancel context.CancelFunc
}

func NewBaseMonitor(name string) *BaseMonitor {
	return &BaseMonitor{
		name: name,
	}
}

func (m *BaseMonitor) Name() string {
	return m.name
}

func (m *BaseMonitor) Initialize(config *core.Config) error {
	m.config = config
	return nil
}

func (m *BaseMonitor) Start(ctx context.Context, eventChan chan<- *core.ExecutionRecord) error {
	m.ctx, m.cancel = context.WithCancel(ctx)
	return nil
}

func (m *BaseMonitor) Stop() error {
	if m.cancel != nil {
		m.cancel()
	}
	return nil
}

type MonitorRegistry struct {
	monitors map[string]Monitor
}

func NewMonitorRegistry() *MonitorRegistry {
	return &MonitorRegistry{
		monitors: make(map[string]Monitor),
	}
}

func (r *MonitorRegistry) Register(monitor Monitor) {
	r.monitors[monitor.Name()] = monitor
}

func (r *MonitorRegistry) Get(name string) (Monitor, bool) {
	monitor, exists := r.monitors[name]
	return monitor, exists
}

func (r *MonitorRegistry) All() []Monitor {
	var monitors []Monitor
	for _, m := range r.monitors {
		monitors = append(monitors, m)
	}
	return monitors
}

func (r *MonitorRegistry) StartAll(ctx context.Context, eventChan chan<- *core.ExecutionRecord) error {
	for _, monitor := range r.monitors {
		if err := monitor.Start(ctx, eventChan); err != nil {
			return err
		}
	}
	return nil
}

func (r *MonitorRegistry) StopAll() error {
	for _, monitor := range r.monitors {
		if err := monitor.Stop(); err != nil {
			return err
		}
	}
	return nil
}

func EnrichExecutionRecord(monitor Monitor, record *core.ExecutionRecord) {
	executable, _ := record.Metadata["executable"].(string)
	if executable != "" {
		return
	}
	parsed, err := monitor.ParseCommand(record.Command, record.Args)
	if err != nil {
		return
	}
	enrichPackages(record, parsed)
	enrichMetadata(record, parsed)
}

func enrichPackages(record, parsed *core.ExecutionRecord) {
	if len(record.PackagesAffected) == 0 {
		record.PackagesAffected = parsed.PackagesAffected
	}
}

func enrichMetadata(record, parsed *core.ExecutionRecord) {
	if len(parsed.Metadata) == 0 {
		return
	}
	if record.Metadata == nil {
		record.Metadata = make(map[string]interface{})
	}
	for key, value := range parsed.Metadata {
		if _, exists := record.Metadata[key]; !exists {
			record.Metadata[key] = value
		}
	}
}

func newExecutionRecord(tool, cmd string, args []string) *core.ExecutionRecord {
	return &core.ExecutionRecord{
		Tool:     tool,
		Command:  cmd,
		Args:     args,
		Metadata: make(map[string]interface{}),
	}
}

func metadataFile(dir, name string) []byte {
	if !filepath.IsAbs(dir) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(name)
	if err != nil {
		return nil
	}
	valid := info.Mode().IsRegular() && info.Size() <= metadataLimit
	if !valid {
		return nil
	}
	return readMetadata(root, name)
}

func readMetadata(root *os.Root, name string) []byte {
	file, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, metadataLimit+1))
	invalid := err != nil || len(data) > metadataLimit
	if invalid {
		return nil
	}
	return data
}

func installedPath(root, name string) string {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	path, err := filepath.EvalSymlinks(filepath.Join(base, name))
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(base, path)
	valid := err == nil && filepath.IsLocal(rel) && filepath.IsAbs(base)
	if !valid {
		return ""
	}
	return path
}

func managerOutput(env []string, name string, args ...string) ([]byte, error) {
	if !isInventoryCommand(name) {
		return nil, fmt.Errorf("unsupported inventory command: %s", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- The executable is allowlisted above and inventory callers pass explicit arguments without a shell.
	cmd.WaitDelay = time.Second
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	return cmd.Output()
}

func isInventoryCommand(name string) bool {
	switch name {
	case homebrewCommandName, npmCommandName, pnpmCommandName, bunCommandName, pipCommandName, pip3CommandName, uvCommandName, "go", "cargo":
		return true
	default:
		return false
	}
}
