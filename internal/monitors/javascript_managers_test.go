package monitors

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yowainwright/diu/internal/core"
)

func TestPNPMParseCommand(t *testing.T) {
	monitor := NewPNPMMonitor().(*PNPMMonitor)
	record, err := monitor.ParseCommand("pnpm", []string{"add", "-g", "typescript@5.5.0", "@scope/tool@1.2.3"})
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	assertPNPMParseRecord(t, record)
}

func assertPNPMParseRecord(t *testing.T, record *core.ExecutionRecord) {
	t.Helper()

	if record.Tool != core.ToolPNPM {
		t.Fatalf("Tool = %s, want %s", record.Tool, core.ToolPNPM)
	}
	wantPackages := []string{"typescript", "@scope/tool"}
	if !slices.Equal(record.PackagesAffected, wantPackages) {
		t.Fatalf("PackagesAffected = %#v, want %#v", record.PackagesAffected, wantPackages)
	}
	hasAction := record.Metadata["action"] == "install"
	hasGlobal := record.Metadata["global"].(bool)
	hasMetadata := hasAction && hasGlobal
	if !hasMetadata {
		t.Fatalf("Unexpected metadata: %#v", record.Metadata)
	}
}

func TestBunParseCommand(t *testing.T) {
	monitor := NewBunMonitor().(*BunMonitor)

	record, err := monitor.ParseCommand("bun", []string{"x", "eslint@9.0.0"})
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	if record.Tool != core.ToolBun {
		t.Fatalf("Tool = %s, want %s", record.Tool, core.ToolBun)
	}
	hasOnePackage := len(record.PackagesAffected) == 1
	hasPackage := hasOnePackage && record.PackagesAffected[0] == "eslint"
	if !hasPackage {
		t.Fatalf("PackagesAffected = %#v, want eslint", record.PackagesAffected)
	}
	if record.Metadata["action"] != "exec" {
		t.Fatalf("Unexpected metadata: %#v", record.Metadata)
	}
}

func TestJavaScriptManagerParseCommandVariants(t *testing.T) {
	for _, tt := range javaScriptManagerParseCases {
		t.Run(tt.name, func(t *testing.T) {
			assertJavaScriptManagerParse(t, tt)
		})
	}
}

type javaScriptManagerParseCase struct {
	name        string
	args        []string
	wantAction  string
	wantPackage string
	wantMetaKey string
	wantMeta    interface{}
}

var javaScriptManagerParseCases = []javaScriptManagerParseCase{
	{
		name:        "remove",
		args:        []string{"remove", "--filter", "workspace", "tsx@4.19.0"},
		wantAction:  "uninstall",
		wantPackage: "tsx",
	},
	{name: "update all", args: []string{"update"}, wantMetaKey: "update_all", wantMeta: true},
	{name: "run script", args: []string{"run", "build"}, wantAction: "run", wantMetaKey: "script", wantMeta: "build"},
	{name: "list", args: []string{"list", "--depth=0"}, wantAction: "list"},
}

func assertJavaScriptManagerParse(t *testing.T, test javaScriptManagerParseCase) {
	t.Helper()

	record := parseJavaScriptManagerCommand(core.ToolPNPM, pnpmCommandName, test.args)
	assertJavaScriptAction(t, record, test.wantAction)
	assertJavaScriptPackage(t, record, test.wantPackage)
	assertJavaScriptMetadata(t, record, test.wantMetaKey, test.wantMeta)
}

func assertJavaScriptAction(t *testing.T, record *core.ExecutionRecord, want string) {
	t.Helper()

	actionOK := want == "" || record.Metadata["action"] == want
	if !actionOK {
		t.Fatalf("action = %#v, want %s", record.Metadata["action"], want)
	}
}

func assertJavaScriptPackage(t *testing.T, record *core.ExecutionRecord, want string) {
	t.Helper()

	packageOK := want == "" || packageAffectedMatches(record, want)
	if !packageOK {
		t.Fatalf("PackagesAffected = %#v, want %s", record.PackagesAffected, want)
	}
}

func assertJavaScriptMetadata(t *testing.T, record *core.ExecutionRecord, key string, want interface{}) {
	t.Helper()

	metaOK := key == "" || record.Metadata[key] == want
	if !metaOK {
		t.Fatalf("%s = %#v, want %#v", key, record.Metadata[key], want)
	}
}

func packageAffectedMatches(record *core.ExecutionRecord, expected string) bool {
	hasOnePackage := len(record.PackagesAffected) == 1
	hasExpectedPackage := hasOnePackage && record.PackagesAffected[0] == expected
	return hasExpectedPackage
}

func TestParseSimplePackageLines(t *testing.T) {
	output := `
/Users/test/.local/share/pnpm/global/5
├── @scope/tool@1.2.3
└── tsx 4.19.0
- prettier@3.3.0
`

	packages := parseSimplePackageLines(core.ToolPNPM, output)
	if len(packages) != 3 {
		t.Fatalf("Expected 3 packages, got %#v", packages)
	}
	assertPackageNameVersion(t, packages[0], "@scope/tool", "1.2.3")
	assertPackageNameVersion(t, packages[1], "tsx", "4.19.0")
	assertPackageNameVersion(t, packages[2], "prettier", "3.3.0")
}

func assertPackageNameVersion(t *testing.T, pkg *core.PackageInfo, name, version string) {
	t.Helper()

	if pkg.Name != name {
		t.Fatalf("Unexpected package name: %#v", pkg)
	}
	if pkg.Version != version {
		t.Fatalf("Unexpected package version: %#v", pkg)
	}
}

func TestSplitPackageVersion(t *testing.T) {
	tests := map[string][2]string{
		"":                 {"", ""},
		"typescript":       {"typescript", ""},
		"typescript@5.5.0": {"typescript", "5.5.0"},
		"@scope/tool":      {"@scope/tool", ""},
		"@scope/tool@1.2":  {"@scope/tool", "1.2"},
	}

	for input, want := range tests {
		name, version := splitPackageVersion(input)
		nameMatches := name == want[0]
		versionMatches := version == want[1]
		resultMatches := nameMatches && versionMatches
		if !resultMatches {
			t.Fatalf("splitPackageVersion(%q) = %q, %q; want %#v", input, name, version, want)
		}
	}
}

func TestPNPMGetInstalledPackagesWithFakePNPM(t *testing.T) {
	prependFakeCommand(t, pnpmCommandName, fakePNPMListScript)
	monitor := initializedPNPMMonitor(t)
	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	assertPNPMInstalledPackages(t, packages)
}

const fakePNPMListScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "-g" ] && [ "$3" = "--depth=0" ] && [ "$4" = "--json" ]; then
  printf '%s\n' '[{"dependencies":{"tsx":{"version":"4.19.0","path":"/pnpm/tsx"},"@scope/tool":{"version":"1.2.3"}}}]'
  exit 0
fi
exit 2
`

func initializedPNPMMonitor(t *testing.T) *PNPMMonitor {
	t.Helper()

	config := core.DefaultConfig()
	monitor := NewPNPMMonitor().(*PNPMMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func assertPNPMInstalledPackages(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	if len(packages) != 2 {
		t.Fatalf("Expected 2 packages, got %#v", packages)
	}
	assertPNPMFirstPackage(t, packages[0])
	assertPNPMSecondPackage(t, packages[1])
}

func assertPNPMFirstPackage(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	firstNameMatches := pkg.Name == "@scope/tool"
	firstVersionMatches := pkg.Version == "1.2.3"
	firstPackageMatches := firstNameMatches && firstVersionMatches
	if !firstPackageMatches {
		t.Fatalf("Unexpected first package: %#v", pkg)
	}
}

func assertPNPMSecondPackage(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	secondNameMatches := pkg.Name == "tsx"
	secondVersionMatches := pkg.Version == "4.19.0"
	secondPathMatches := pkg.Path == ""
	secondPackageMatches := secondNameMatches && secondVersionMatches && secondPathMatches
	if !secondPackageMatches {
		t.Fatalf("Unexpected second package: %#v", pkg)
	}
}

func TestBunGetInstalledPackagesWithFakeBun(t *testing.T) {
	prependFakeCommand(t, bunCommandName, fakeBunListScript)
	monitor := initializedBunMonitor(t)
	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	assertBunInstalledPackages(t, packages)
}

const fakeBunListScript = `#!/bin/sh
if [ "$1" = "pm" ] && [ "$2" = "ls" ] && [ "$3" = "-g" ] && [ "$4" = "--json" ]; then
  printf '%s\n' '{"dependencies":{"prettier":{"version":"3.3.0"}}}'
  exit 0
fi
exit 2
`

func initializedBunMonitor(t *testing.T) *BunMonitor {
	t.Helper()

	config := core.DefaultConfig()
	monitor := NewBunMonitor().(*BunMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func assertBunInstalledPackages(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	hasOnePackage := len(packages) == 1
	hasPackageName := hasOnePackage && packages[0].Name == "prettier"
	hasPackageVersion := hasOnePackage && packages[0].Version == "3.3.0"
	hasExpectedPackage := hasPackageName && hasPackageVersion
	if !hasExpectedPackage {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
}

func TestPNPMGetInstalledPackagesFallsBackToText(t *testing.T) {
	prependFakeCommand(t, pnpmCommandName, fakePNPMFallbackListScript)
	monitor := initializedPNPMMonitor(t)
	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	assertPNPMFallbackPackages(t, packages)
}

const fakePNPMFallbackListScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "-g" ] && [ "$3" = "--depth=0" ] && [ "$4" = "--json" ]; then
  printf 'not json\n'
  exit 0
fi
if [ "$1" = "list" ] && [ "$2" = "-g" ] && [ "$3" = "--depth=0" ]; then
  printf '├── tsx 4.19.0\n'
  exit 0
fi
exit 2
`

func assertPNPMFallbackPackages(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	hasOnePackage := len(packages) == 1
	hasPackageName := hasOnePackage && packages[0].Name == "tsx"
	hasPackageVersion := hasOnePackage && packages[0].Version == "4.19.0"
	hasExpectedPackage := hasPackageName && hasPackageVersion
	if !hasExpectedPackage {
		t.Fatalf("Unexpected packages: %#v", packages)
	}
}

func TestBunGetInstalledPackagesReturnsTextError(t *testing.T) {
	prependFakeCommand(t, bunCommandName, `#!/bin/sh
exit 2
`)

	config := core.DefaultConfig()

	monitor := NewBunMonitor().(*BunMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if _, err := monitor.GetInstalledPackages(); err == nil {
		t.Fatal("Expected error for failed bun list")
	}
}

func TestBunGetInstalledPackagesWithoutGlobalManifest(t *testing.T) {
	prependFakeCommand(t, bunCommandName, `#!/bin/sh
printf '%s\n' 'error: No package.json was found for directory "/custom/bun/global"' >&2
printf '%s\n' 'note: Run "bun init" to initialize a project' >&2
exit 1
`)
	packages, err := initializedBunMonitor(t).GetInstalledPackages()
	if err != nil {
		t.Fatalf("Empty global inventory returned an error: %v", err)
	}
	if len(packages) != 0 {
		t.Fatalf("Empty global inventory returned packages: %#v", packages)
	}
}

func TestBunGetInstalledPackagesWithEmptyGlobalDirectory(t *testing.T) {
	if _, err := exec.LookPath(bunCommandName); err != nil {
		t.Skip("bun is not installed")
	}
	emptyBunHome(t)
	packages, err := initializedBunMonitor(t).GetInstalledPackages()
	if err != nil {
		t.Fatalf("Empty global directory returned an error: %v", err)
	}
	if len(packages) != 0 {
		t.Fatalf("Empty global directory returned packages: %#v", packages)
	}
}

func TestBunGetInstalledPackagesRejectsAdditionalErrors(t *testing.T) {
	prependFakeCommand(t, bunCommandName, `#!/bin/sh
printf '%s\n' 'error: No package.json was found for directory "/custom/bun/global"' >&2
printf '%s\n' 'error: permission denied' >&2
printf '%s\n' 'note: Run "bun init" to initialize a project' >&2
exit 1
`)
	if _, err := initializedBunMonitor(t).GetInstalledPackages(); err == nil {
		t.Fatal("Expected error instead of empty inventory")
	}
}

func TestPNPMGetInstalledPackagesReportsInactiveShim(t *testing.T) {
	prependFakeCommand(t, pnpmCommandName, `#!/bin/sh
printf '%s\n' 'mise ERROR No version is set for shim: pnpm' >&2
exit 1
`)
	_, err := initializedPNPMMonitor(t).GetInstalledPackages()
	reportsInactiveShim := err != nil && strings.Contains(err.Error(), "No version is set for shim: pnpm")
	if !reportsInactiveShim {
		t.Fatalf("Expected inactive shim diagnostic, got %v", err)
	}
}

func TestJavaScriptManagerGetInstalledPackagesPreservesFailures(t *testing.T) {
	for _, tool := range []string{pnpmCommandName, bunCommandName} {
		t.Run(tool, func(t *testing.T) {
			assertJavaScriptManagerListFailure(t, tool, "")
			assertJavaScriptManagerListFailure(t, tool, "├── tsx@4.19.0")
		})
	}
}

func assertJavaScriptManagerListFailure(t *testing.T, tool, output string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s' '" + output + "'\nprintf '%s\\n' 'permission denied' >&2\nexit 1\n"
	prependFakeCommand(t, tool, script)
	monitor, err := NewMonitor(tool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = monitor.GetInstalledPackages()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("Expected original process error, got %v", err)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Process diagnostic was lost: %v", err)
	}
}

func TestJavaScriptManagerStart(t *testing.T) {
	eventChan := make(chan *core.ExecutionRecord)
	if err := NewPNPMMonitor().(*PNPMMonitor).Start(context.Background(), eventChan); err != nil {
		t.Fatalf("PNPM Start failed: %v", err)
	}
	if err := NewBunMonitor().(*BunMonitor).Start(context.Background(), eventChan); err != nil {
		t.Fatalf("Bun Start failed: %v", err)
	}
}

const nodeMetadataJSON = `{"name":"@scope/tool","version":"1.2.3","description":"A local CLI","homepage":"https://example.test/tool"}`

const fakeNodeMetadataScript = `#!/bin/sh
if [ "$1" = "root" ] && [ "$2" = "-g" ]; then
  printf '%s\n' "$DIU_NODE_ROOT"
  exit 0
fi
if [ "$1" = "list" ] || [ "$1" = "pm" ]; then
  printf '%s\n' "$DIU_NODE_LIST"
  exit 0
fi
exit 2
`

func TestNodeInstalledMetadata(t *testing.T) {
	for _, tool := range []string{core.ToolNPM, core.ToolPNPM, core.ToolBun} {
		t.Run(tool, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "global packages", "node_modules")
			path := writeInstalledNodeMetadata(t, root, "@scope/tool", nodeMetadataJSON)
			output := `{"dependencies":{"@scope/tool":{"version":"1.2.3"}}}`
			if tool == core.ToolBun {
				output = filepath.Dir(root) + " node_modules (1 installed)\n└── @scope/tool@1.2.3\n"
			}
			packages := installedNodePackages(t, tool, output, root)
			assertInstalledNodeMetadata(t, packages, path)
		})
	}
}

func assertInstalledNodeMetadata(t *testing.T, packages []*core.PackageInfo, path string) {
	t.Helper()
	if len(packages) != 1 {
		t.Fatalf("Installed package list changed: %#v", packages)
	}
	pkg := packages[0]
	assertNodePackageIdentity(t, pkg)
	if pkg.Description != "A local CLI" {
		t.Fatalf("Description = %q, want installed description", pkg.Description)
	}
	if pkg.Homepage != "https://example.test/tool" {
		t.Fatalf("Homepage = %q, want installed homepage", pkg.Homepage)
	}
	if pkg.Path != path {
		t.Fatalf("Path = %q, want %q", pkg.Path, path)
	}
}

func installedNodePackages(t *testing.T, tool, output, root string) []*core.PackageInfo {
	t.Helper()
	t.Setenv("DIU_NODE_LIST", output)
	t.Setenv("DIU_NODE_ROOT", root)
	prependFakeCommand(t, tool, fakeNodeMetadataScript)
	monitor, err := NewMonitor(tool)
	if err != nil {
		t.Fatal(err)
	}
	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatal(err)
	}
	return packages
}

func writeInstalledNodeMetadata(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "package.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func assertNodePackageIdentity(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()
	hasIdentity := pkg.Name == "@scope/tool" && pkg.Version == "1.2.3"
	if !hasIdentity {
		t.Fatalf("Installed package identity changed: %#v", pkg)
	}
}

func TestNodeInstalledRejectsUnverifiedPath(t *testing.T) {
	root := t.TempDir()
	outside := writeInstalledNodeMetadata(t, t.TempDir(), "tool", nodeMetadataJSON)
	if err := os.Symlink(outside, filepath.Join(root, "@scope")); err != nil {
		t.Fatal(err)
	}
	writeInstalledNodeMetadata(t, outside, "tool", nodeMetadataJSON)
	listing := `{"dependencies":{"@scope/tool":{"version":"1.2.3"},"wrong":{"path":"/missing","version":"2"}}}`
	for _, pkg := range installedNodePackages(t, "npm", listing, root) {
		unverified := pkg.Path != "" || pkg.Description != ""
		if unverified {
			t.Errorf("unverified package: %#v", pkg)
		}
	}
}

func emptyBunHome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("BUN_INSTALL", root)
	t.Setenv("BUN_INSTALL_GLOBAL_DIR", filepath.Join(root, "global"))
	t.Chdir(root)
	if err := os.WriteFile("package.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	lock := `{"lockfileVersion":1,"workspaces":{"":{}},"packages":{}}`
	if err := os.WriteFile("bun.lock", []byte(lock), 0600); err != nil {
		t.Fatal(err)
	}

}

func TestNodeInstalledBunJSONWithoutPaths(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GLOBAL_DIR", root)
	path := writeInstalledNodeMetadata(t, filepath.Join(root, "node_modules"), "@scope/tool", nodeMetadataJSON)
	prependFakeCommand(t, "bun", `#!/bin/sh
if [ "$4" = --json ]; then
 echo '{"dependencies":{"@scope/tool":{"version":"1.2.3"}}}'
else
 printf '%s node_modules (1 installed)\n' "$GLOBAL_DIR"
fi
`)
	packages, err := NewBunMonitor().GetInstalledPackages()
	if err != nil {
		t.Fatal(err)
	}
	assertInstalledNodeMetadata(t, packages, path)
}
