package monitors

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yowainwright/diu/internal/core"
)

const fakePip3JSONScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--format=json" ]; then
  printf '%s\n' '[{"name":"requests","version":"2.32.0"},{"name":"rich","version":"13.7.0"}]'
  exit 0
fi
exit 2
`

const fakePipJSONScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--format=json" ]; then
  printf '%s\n' '[{"name":"click","version":"8.1.7"}]'
  exit 0
fi
exit 2
`

const fakePipTextFallbackScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--format=json" ]; then
  printf 'not json\n'
  exit 0
fi
if [ "$1" = "list" ]; then
  printf 'Package Version\n------- -------\nrequests 2.32.0\nrich 13.7.0\n'
  exit 0
fi
exit 2
`

const fakeUVToolListScript = `#!/bin/sh
if [ "$1" = "tool" ] && [ "$2" = "list" ]; then
  printf 'ruff v0.5.0\n- ruff\nblack 24.4.2\n'
  exit 0
fi
exit 2
`

const fakeUVPipListFallbackScript = `#!/bin/sh
if [ "$1" = "tool" ] && [ "$2" = "list" ]; then
  exit 2
fi
if [ "$1" = "pip" ] && [ "$2" = "list" ] && [ "$3" = "--format=json" ]; then
  printf '[{"name":"httpx","version":"0.27.0"}]\n'
  exit 0
fi
exit 2
`

type pythonParseCase struct {
	name        string
	args        []string
	wantAction  string
	wantPackage string
}

type pythonParseMonitor interface {
	ParseCommand(command string, args []string) (*core.ExecutionRecord, error)
}

type pythonPackageMonitor interface {
	GetInstalledPackages() ([]*core.PackageInfo, error)
}

var uvParseCommandCases = []pythonParseCase{
	{name: "pip install", args: []string{"pip", "install", "httpx>=0.27"}, wantAction: "pip_install", wantPackage: "httpx"},
	{name: "pip uninstall", args: []string{"pip", "uninstall", "httpx"}, wantAction: "pip_uninstall", wantPackage: "httpx"},
	{name: "pip list", args: []string{"pip", "list"}, wantAction: "pip_list"},
	{name: "pip freeze", args: []string{"pip", "freeze"}, wantAction: "pip_freeze"},
	{name: "tool uninstall", args: []string{"tool", "uninstall", "ruff"}, wantAction: "tool_uninstall", wantPackage: "ruff"},
	{name: "tool run", args: []string{"tool", "run", "ruff"}, wantAction: "tool_run", wantPackage: "ruff"},
	{name: "tool run from package", args: []string{"tool", "run", "--from", "ruff", "ruff"}, wantAction: "tool_run", wantPackage: "ruff"},
	{name: "tool list", args: []string{"tool", "list"}, wantAction: "tool_list"},
	{name: "add", args: []string{"add", "pytest"}, wantAction: "add", wantPackage: "pytest"},
	{name: "remove", args: []string{"remove", "pytest"}, wantAction: "remove", wantPackage: "pytest"},
	{name: "sync", args: []string{"sync"}, wantAction: "sync"},
}

func TestPipParseCommand(t *testing.T) {
	monitor := NewPipMonitor().(*PipMonitor)

	record, err := monitor.ParseCommand("pip", []string{"install", "requests==2.32.0", "rich[all]>=13", "-r", "requirements.txt"})
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	if record.Tool != core.ToolPip {
		t.Fatalf("Tool = %s, want %s", record.Tool, core.ToolPip)
	}
	wantPackages := []string{"requests", "rich"}
	if !slices.Equal(record.PackagesAffected, wantPackages) {
		t.Fatalf("PackagesAffected = %#v, want %#v", record.PackagesAffected, wantPackages)
	}
	if record.Metadata["action"] != "install" {
		t.Fatalf("Unexpected metadata: %#v", record.Metadata)
	}
}

func TestPipParseCommandVariants(t *testing.T) {
	monitor := NewPipMonitor().(*PipMonitor)
	tests := []struct {
		name        string
		args        []string
		wantAction  string
		wantPackage string
	}{
		{name: "uninstall", args: []string{"uninstall", "-y", "requests"}, wantAction: "uninstall", wantPackage: "requests"},
		{name: "list", args: []string{"list"}, wantAction: "list"},
		{name: "freeze", args: []string{"freeze"}, wantAction: "freeze"},
		{name: "show", args: []string{"show", "rich"}, wantAction: "show", wantPackage: "rich"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record, err := monitor.ParseCommand("pip", tt.args)
			if err != nil {
				t.Fatalf("ParseCommand failed: %v", err)
			}
			if record.Metadata["action"] != tt.wantAction {
				t.Fatalf("action = %#v, want %s", record.Metadata["action"], tt.wantAction)
			}
			hasPackageWant := tt.wantPackage != ""
			packageMatches := pythonPackageAffectedMatches(record, tt.wantPackage)
			packageOK := !hasPackageWant || packageMatches
			if !packageOK {
				t.Fatalf("PackagesAffected = %#v, want %s", record.PackagesAffected, tt.wantPackage)
			}
		})
	}
}

func pythonPackageAffectedMatches(record *core.ExecutionRecord, expected string) bool {
	hasOnePackage := len(record.PackagesAffected) == 1
	hasExpectedPackage := hasOnePackage && record.PackagesAffected[0] == expected
	return hasExpectedPackage
}

func TestPipGetInstalledPackagesWithFakePip(t *testing.T) {
	prependFakeCommand(t, pip3CommandName, fakePip3JSONScript)
	monitor := initializedPipMonitor(t)
	assertPipCommandName(t, monitor, pip3CommandName)

	packages := installedPythonPackages(t, monitor)
	assertPythonPackageTool(t, packages, 2, "requests", core.ToolPip)
}

func TestPipGetInstalledPackagesFallsBackToPipCommand(t *testing.T) {
	setOnlyFakeCommand(t, pipCommandName, fakePipJSONScript)
	monitor := initializedPipMonitor(t)
	assertPipCommandName(t, monitor, pipCommandName)

	packages := installedPythonPackages(t, monitor)
	assertPythonPackage(t, packages, 1, "click", "8.1.7")
}

func TestPipGetInstalledPackagesFallsBackToText(t *testing.T) {
	prependFakeCommand(t, pip3CommandName, fakePipTextFallbackScript)
	monitor := initializedPipMonitor(t)

	packages := installedPythonPackages(t, monitor)
	assertPythonPackage(t, packages, 2, "requests", "2.32.0")
}

func TestPipGetInstalledPackagesRejectsUnsupportedCommand(t *testing.T) {
	monitor := NewPipMonitor().(*PipMonitor)
	monitor.commandName = "python"

	if _, err := monitor.GetInstalledPackages(); err == nil {
		t.Fatal("Expected unsupported pip command error")
	}
}

func TestUVParseCommand(t *testing.T) {
	monitor := NewUVMonitor().(*UVMonitor)

	record, err := monitor.ParseCommand("uv", []string{"tool", "install", "ruff==0.5.0"})
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	if record.Tool != core.ToolUV {
		t.Fatalf("Tool = %s, want %s", record.Tool, core.ToolUV)
	}
	assertPythonPackageAffected(t, record, "ruff")
	if record.Metadata["action"] != "tool_install" {
		t.Fatalf("Unexpected metadata: %#v", record.Metadata)
	}
}

func TestUVParseCommandVariants(t *testing.T) {
	monitor := NewUVMonitor().(*UVMonitor)
	assertPythonParseCommandCases(t, monitor, "uv", uvParseCommandCases)
}

func TestUVToolRunTracksOnlyTheProvidingPackage(t *testing.T) {
	cases := []pythonParseCase{
		{name: "command arguments", args: []string{"ruff", "check", "."}, wantPackage: "ruff"},
		{name: "from package", args: []string{"--from", "httpie", "http", "GET", "example.com"}, wantPackage: "httpie"},
		{name: "from equals", args: []string{"--from=httpie>=3", "http", "GET"}, wantPackage: "httpie"},
		{name: "version", args: []string{"ruff@0.5.0", "check"}, wantPackage: "ruff"},
		{name: "tool flags", args: []string{"--python", "3.12", "--with", "plugin", "ruff", "check"}, wantPackage: "ruff"},
		{name: "global flags", args: []string{"--color", "always", "--directory", "workspace", "-p", "3.12", "ruff", "check"}, wantPackage: "ruff"},
		{name: "index flag", args: []string{"--index", "https://example.com/simple", "--from", "httpie", "http", "GET"}, wantPackage: "httpie"},
		{name: "boolean flags", args: []string{"--isolated", "--offline", "ruff", "check"}, wantPackage: "ruff"},
		{name: "argument named from", args: []string{"ruff", "--from", "other"}, wantPackage: "ruff"},
		{name: "separator", args: []string{"--", "ruff", "check"}, wantPackage: "ruff"},
		{name: "empty separator", args: []string{"--"}},
		{name: "missing command", args: []string{"--python", "3.12"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			assertUVToolRunPackage(t, tt)
		})
	}
}

func assertUVToolRunPackage(t *testing.T, tt pythonParseCase) {
	t.Helper()
	args := append([]string{"tool", "run"}, tt.args...)
	record, err := NewUVMonitor().ParseCommand("uv", args)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if tt.wantPackage != "" {
		want = []string{tt.wantPackage}
	}
	if !slices.Equal(record.PackagesAffected, want) {
		t.Fatalf("packages = %v, want %v", record.PackagesAffected, want)
	}
}

func TestUVGetInstalledPackagesWithFakeUV(t *testing.T) {
	prependFakeCommand(t, uvCommandName, fakeUVToolListScript)
	monitor := initializedUVMonitor(t)

	packages := installedPythonPackages(t, monitor)
	assertPythonPackage(t, packages, 2, "ruff", "v0.5.0")
}

func TestUVGetInstalledPackagesPreservesToolListError(t *testing.T) {
	prependFakeCommand(t, uvCommandName, fakeUVPipListFallbackScript)
	monitor := initializedUVMonitor(t)

	if _, err := monitor.GetInstalledPackages(); err == nil {
		t.Fatal("failed tool scan returned project packages instead of an error")
	}
}

func TestUVGetInstalledPackagesPreservesEmptyToolList(t *testing.T) {
	script := strings.Replace(fakeUVPipListFallbackScript, "exit 2\nfi", "exit 0\nfi", 1)
	prependFakeCommand(t, uvCommandName, script)
	monitor := initializedUVMonitor(t)

	packages := installedPythonPackages(t, monitor)
	if len(packages) != 0 {
		t.Fatalf("empty tool scan returned project packages: %+v", packages)
	}
}

func TestPoetryParseCommand(t *testing.T) {
	monitor := NewPoetryMonitor().(*PoetryMonitor)

	record, err := monitor.ParseCommand("poetry", []string{"self", "add", "poetry-plugin-export==1.8.0"})
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	if record.Tool != core.ToolPoetry {
		t.Fatalf("Tool = %s, want %s", record.Tool, core.ToolPoetry)
	}
	assertPythonPackageAffected(t, record, "poetry-plugin-export")
	if record.Metadata["action"] != "self_add" {
		t.Fatalf("Unexpected metadata: %#v", record.Metadata)
	}
}

func TestPoetryParseCommandVariants(t *testing.T) {
	monitor := NewPoetryMonitor().(*PoetryMonitor)
	tests := []struct {
		name        string
		args        []string
		wantAction  string
		wantPackage string
	}{
		{name: "add", args: []string{"add", "pendulum>=3"}, wantAction: "add", wantPackage: "pendulum"},
		{name: "remove", args: []string{"remove", "pendulum"}, wantAction: "remove", wantPackage: "pendulum"},
		{name: "update", args: []string{"update", "pendulum"}, wantAction: "update", wantPackage: "pendulum"},
		{name: "show", args: []string{"show", "pendulum"}, wantAction: "show", wantPackage: "pendulum"},
		{name: "install", args: []string{"install"}, wantAction: "install"},
		{name: "self remove", args: []string{"self", "remove", "poetry-plugin-export"}, wantAction: "self_remove", wantPackage: "poetry-plugin-export"},
		{name: "self show", args: []string{"self", "show"}, wantAction: "self_show"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record, err := monitor.ParseCommand("poetry", tt.args)
			if err != nil {
				t.Fatalf("ParseCommand failed: %v", err)
			}
			if record.Metadata["action"] != tt.wantAction {
				t.Fatalf("action = %#v, want %s", record.Metadata["action"], tt.wantAction)
			}
			assertOptionalPythonPackageAffected(t, record, tt.wantPackage)
		})
	}
}

func assertPythonPackage(t *testing.T, packages []*core.PackageInfo, count int, name, version string) {
	t.Helper()

	if len(packages) != count {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
	firstPackage := packages[0]
	if firstPackage.Name != name {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
	if firstPackage.Version != version {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
}

func initializedPipMonitor(t *testing.T) *PipMonitor {
	t.Helper()

	config := pythonProcessConfig()
	monitor := NewPipMonitor().(*PipMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func initializedUVMonitor(t *testing.T) *UVMonitor {
	t.Helper()

	config := pythonProcessConfig()
	monitor := NewUVMonitor().(*UVMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func pythonProcessConfig() *core.Config {
	config := core.DefaultConfig()
	return config
}

func installedPythonPackages(t *testing.T, monitor pythonPackageMonitor) []*core.PackageInfo {
	t.Helper()

	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	return packages
}

func assertPipCommandName(t *testing.T, monitor *PipMonitor, expected string) {
	t.Helper()

	if monitor.commandName != expected {
		t.Fatalf("commandName = %s, want %s", monitor.commandName, expected)
	}
}

func assertPythonPackageTool(t *testing.T, packages []*core.PackageInfo, count int, name, tool string) {
	t.Helper()

	if len(packages) != count {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
	firstPackage := packages[0]
	if firstPackage.Name != name {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
	if firstPackage.Tool != tool {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
}

func assertPythonParseCommandCases(t *testing.T, monitor pythonParseMonitor, command string, cases []pythonParseCase) {
	t.Helper()

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			assertPythonParseCommandCase(t, monitor, command, tt)
		})
	}
}

func assertPythonParseCommandCase(t *testing.T, monitor pythonParseMonitor, command string, tt pythonParseCase) {
	t.Helper()

	record, err := monitor.ParseCommand(command, tt.args)
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	if record.Metadata["action"] != tt.wantAction {
		t.Fatalf("action = %#v, want %s", record.Metadata["action"], tt.wantAction)
	}
	assertOptionalPythonPackageAffected(t, record, tt.wantPackage)
}

func assertPythonPackageAffected(t *testing.T, record *core.ExecutionRecord, expected string) {
	t.Helper()

	if !pythonPackageAffectedMatches(record, expected) {
		t.Fatalf("PackagesAffected = %#v, want %s", record.PackagesAffected, expected)
	}
}

func assertOptionalPythonPackageAffected(t *testing.T, record *core.ExecutionRecord, expected string) {
	t.Helper()

	if expected == "" {
		return
	}
	assertPythonPackageAffected(t, record, expected)
}

func TestParsePythonPackageLines(t *testing.T) {
	output := `Package Version
------- -------
requests 2.32.0
rich 13.7.0
`
	packages := parsePythonPackageLines(core.ToolPip, output)
	if len(packages) != 2 {
		t.Fatalf("Expected 2 packages, got %#v", packages)
	}
	assertPythonPackage(t, packages, 2, "requests", "2.32.0")
}

func TestPoetryInitializeAndLifecycleWithFakePoetry(t *testing.T) {
	prependFakeCommand(t, poetryCommandName, "#!/bin/sh\nexit 0\n")
	monitor := initializedPoetryMonitor(t)

	assertPoetryHasNoGlobalInventory(t, monitor)
	assertPoetryStart(t, monitor)
}

func initializedPoetryMonitor(t *testing.T) *PoetryMonitor {
	t.Helper()

	config := pythonProcessConfig()
	monitor := NewPoetryMonitor().(*PoetryMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func assertPoetryHasNoGlobalInventory(t *testing.T, monitor *PoetryMonitor) {
	t.Helper()

	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	if packages != nil {
		t.Fatalf("Expected no global poetry inventory, got %#v", packages)
	}
}

func assertPoetryStart(t *testing.T, monitor *PoetryMonitor) {
	t.Helper()

	if err := monitor.Start(context.Background(), make(chan *core.ExecutionRecord)); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
}

func TestPythonManagerStart(t *testing.T) {
	eventChan := make(chan *core.ExecutionRecord)
	if err := NewPipMonitor().(*PipMonitor).Start(context.Background(), eventChan); err != nil {
		t.Fatalf("Pip Start failed: %v", err)
	}
	if err := NewUVMonitor().(*UVMonitor).Start(context.Background(), eventChan); err != nil {
		t.Fatalf("UV Start failed: %v", err)
	}
}

func assertPythonMetadata(t *testing.T, pkg *core.PackageInfo, description, homepage string) {
	t.Helper()
	isMismatch := pkg.Description != description || pkg.Homepage != homepage
	if isMismatch {
		t.Fatalf("metadata = (%q, %q), want (%q, %q)", pkg.Description, pkg.Homepage, description, homepage)
	}
}

func TestPythonInstalledMetadata(t *testing.T) {
	root := t.TempDir()
	writePythonMetadataFixture(t, filepath.Join(root, "ruff"), "ruff", "0.5.0", "Summary: Fast Python linter.\nHome-Page: https://ruff.example\n")
	writePythonMetadataFixture(t, filepath.Join(root, "black"), "other", "24.4.2", "Summary: Wrong package.\n")
	t.Setenv("DIU_UV_TOOL_DIR", root)
	script := "#!/bin/sh\nif [ \"$1\" = tool ] && [ \"$2\" = dir ]; then\n  printf '%s' \"$DIU_UV_TOOL_DIR\"\n  exit 0\nfi\n"
	prependFakeCommand(t, uvCommandName, script+strings.TrimPrefix(fakeUVToolListScript, "#!/bin/sh\n"))
	packages := installedPythonPackages(t, initializedUVMonitor(t))
	assertPythonPackage(t, packages, 2, "ruff", "v0.5.0")
	assertPythonMetadata(t, packages[0], "Fast Python linter.", "https://ruff.example")
	assertPythonMetadata(t, packages[1], "", "")
}

func writePythonMetadataFixture(t *testing.T, environment, name, version, fields string) {
	t.Helper()
	directory := filepath.Join(environment, "lib", "python3.12", "site-packages", name+"-"+version+".dist-info")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	metadata := "Metadata-Version: 2.4\nName: " + name + "\nVersion: " + version + "\n" + fields + "\nPackage readme.\n"
	if err := os.WriteFile(filepath.Join(directory, "METADATA"), []byte(metadata), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPipxGetInstalledPackagesReadsMainDistributionMetadata(t *testing.T) {
	root := pipxInventoryFixture(t)
	writePythonMetadataFixture(t, filepath.Join(root, "venvs", "ruff"), "ruff", "0.12.0", "Summary: Python linter.\nProject-URL: Home page, https://ruff.example\n")
	writePythonMetadataFixture(t, filepath.Join(root, "venvs", "ruff@dev"), "ruff", "0.11.0", "Summary: Stale distribution.\n")
	packages := installedPythonPackages(t, NewPipxMonitor())
	assertPythonPackage(t, packages, 2, "ruff", "0.12.0")
	assertPythonMetadata(t, packages[0], "Python linter.", "https://ruff.example")
	if packages[0].Dependencies != nil {
		t.Fatal("private requirements leaked")
	}
	assertPythonMetadata(t, packages[1], "", "")
}

func TestPipActiveRequirements(t *testing.T) {
	script := `#!/bin/sh
case "$1" in
 inspect) echo '{"version":"1","installed":[{"metadata_location":"/env/requests.dist-info","metadata":{"name":"Requests","version":"2.32.0","summary":"HTTP","requires_dist":["absent; extra","rich"]}}]}'; exit 0;;
 show) printf 'Name: Requests\nVersion: 2.32.0\nRequires: Rich\n---\nName: rich\nVersion: 13.7.0\nRequires:\n'; exit 0;;
esac
`
	prependFakeCommand(t, "pip3", script+fakePip3JSONScript)
	packages := installedPythonPackages(t, initializedPipMonitor(t))
	assertPythonPackage(t, packages, 2, "requests", "2.32.0")
	got := packages[0]
	missing := got.Description != "HTTP" || got.Path != "/env/requests.dist-info"
	if missing {
		t.Fatalf("lost inspection: %#v", got)
	}
	if !slices.Equal(got.Dependencies, []string{"rich"}) {
		t.Fatalf("requirements = %v", got.Dependencies)
	}
}
