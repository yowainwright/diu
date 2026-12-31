package monitors

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yowainwright/diu/internal/core"
)

func TestHomebrewMonitor(t *testing.T) {
	monitor := NewHomebrewMonitor()

	if monitor.Name() != "homebrew" {
		t.Errorf("Expected monitor name 'homebrew', got %s", monitor.Name())
	}
}

func TestHomebrewMonitorStart(t *testing.T) {
	if err := NewHomebrewMonitor().(*HomebrewMonitor).Start(context.Background(), make(chan *core.ExecutionRecord)); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
}

var homebrewParseCommandCases = []struct {
	name     string
	args     []string
	expected struct {
		packages []string
		metadata map[string]interface{}
	}
}{
	{
		name: "install command",
		args: []string{"install", "wget"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"wget"},
			metadata: map[string]interface{}{
				"subcommand": "install",
				"type":       "formula",
			},
		},
	},
	{
		name: "install with cask",
		args: []string{"install", "--cask", "firefox"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"firefox"},
			metadata: map[string]interface{}{
				"subcommand": "install",
				"type":       "cask",
			},
		},
	},
	{
		name: "uninstall command",
		args: []string{"uninstall", "wget"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"wget"},
			metadata: map[string]interface{}{
				"subcommand": "uninstall",
				"action":     "uninstall",
			},
		},
	},
	{
		name: "uninstall cask",
		args: []string{"uninstall", "--cask", "firefox"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"firefox"},
			metadata: map[string]interface{}{
				"subcommand": "uninstall",
				"action":     "uninstall",
				"type":       "cask",
			},
		},
	},
	{
		name: "upgrade all",
		args: []string{"upgrade"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: nil,
			metadata: map[string]interface{}{
				"subcommand":  "upgrade",
				"upgrade_all": true,
			},
		},
	},
	{
		name: "upgrade package",
		args: []string{"upgrade", "wget"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"wget"},
			metadata: map[string]interface{}{
				"subcommand": "upgrade",
			},
		},
	},
	{
		name: "reinstall package",
		args: []string{"reinstall", "wget"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"wget"},
			metadata: map[string]interface{}{
				"subcommand": "reinstall",
				"action":     "reinstall",
			},
		},
	},
	{
		name: "tap command",
		args: []string{"tap", "owner/tap"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			metadata: map[string]interface{}{
				"subcommand": "tap",
				"tap":        "owner/tap",
			},
		},
	},
	{
		name: "untap command",
		args: []string{"untap", "owner/tap"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			metadata: map[string]interface{}{
				"subcommand": "untap",
				"untap":      "owner/tap",
			},
		},
	},
	{
		name: "list command",
		args: []string{"list"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: nil,
			metadata: map[string]interface{}{
				"subcommand": "list",
				"action":     "list",
			},
		},
	},
	{
		name: "search command",
		args: []string{"search", "postgres", "client"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			metadata: map[string]interface{}{
				"subcommand":  "search",
				"search_term": "postgres client",
			},
		},
	},
	{
		name: "info command",
		args: []string{"info", "wget"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"wget"},
			metadata: map[string]interface{}{
				"subcommand": "info",
			},
		},
	},
	{
		name: "services command",
		args: []string{"services", "restart", "postgresql"},
		expected: struct {
			packages []string
			metadata map[string]interface{}
		}{
			packages: []string{"postgresql"},
			metadata: map[string]interface{}{
				"subcommand":     "services",
				"service_action": "restart",
			},
		},
	},
}

func TestHomebrewParseCommand(t *testing.T) {
	monitor := NewHomebrewMonitor().(*HomebrewMonitor)

	for _, tt := range homebrewParseCommandCases {
		t.Run(tt.name, func(t *testing.T) {
			assertHomebrewParseCommand(t, monitor, tt.args, tt.expected)
		})
	}
}

func assertHomebrewParseCommand(
	t *testing.T,
	monitor *HomebrewMonitor,
	args []string,
	expected struct {
		packages []string
		metadata map[string]interface{}
	},
) {
	t.Helper()

	record, err := monitor.ParseCommand("brew", args)
	if err != nil {
		t.Fatalf("ParseCommand failed: %v", err)
	}
	assertHomebrewPackages(t, record.PackagesAffected, expected.packages)
	assertHomebrewMetadata(t, record.Metadata, expected.metadata)
}

func assertHomebrewPackages(t *testing.T, got []string, want []string) {
	t.Helper()

	if len(got) != len(want) {
		t.Errorf("Expected %d packages, got %d", len(want), len(got))
	}
	for i, pkg := range want {
		if i >= len(got) {
			continue
		}
		if got[i] != pkg {
			t.Errorf("Expected package %s, got %s", pkg, got[i])
		}
	}
}

func assertHomebrewMetadata(t *testing.T, got map[string]interface{}, want map[string]interface{}) {
	t.Helper()

	for key, expectedVal := range want {
		val, exists := got[key]
		metadataMatches := exists && val == expectedVal
		if !metadataMatches {
			t.Errorf("Expected metadata %s=%v, got %v", key, expectedVal, val)
		}
	}
}

func TestFormulaPackagesUseNewestInstalledVersion(t *testing.T) {
	info := homebrewInstalledInfo{
		Formulae: []homebrewFormula{{
			Name: "node",
			Installed: []homebrewInstallation{
				{Version: "20.0.0", Time: 200},
				{Version: "18.0.0", Time: 100},
			},
		}},
	}
	packages := info.formulaPackages()
	hasOnePackage := len(packages) == 1
	hasVersion := hasOnePackage && packages[0].Version == "20.0.0"
	if !hasVersion {
		t.Fatalf("formula packages = %#v", packages)
	}
}

func TestHomebrewInitialize(t *testing.T) {
	config := core.DefaultConfig()
	monitor := NewHomebrewMonitor()

	err := monitor.Initialize(config)
	if err != nil {
		t.Fatalf("Failed to initialize monitor: %v", err)
	}
}

func TestHomebrewGetInstalledPackagesWithFakeBrew(t *testing.T) {
	prependFakeCommand(t, homebrewCommandName, fakeHomebrewInfoScript)
	config := testHomebrewConfig()
	monitor := initializedHomebrewMonitor(t, config)

	packages := installedHomebrewPackages(t, monitor)
	assertDetectedHomebrewPackages(t, packages)
}

const fakeHomebrewInfoScript = fakeHomebrewMetadataScript + fakeHomebrewListScript

const fakeHomebrewMetadataScript = `#!/bin/sh
if [ "$1" = "info" ] && [ "$2" = "--json=v2" ] && [ "$3" = "--installed" ]; then
  printf '%s\n' '{"formulae":[{"name":"jq","desc":"JSON processor","homepage":"https://jqlang.org/","dependencies":["definition-only"],"installed":[{"version":"1.7.1","time":1704164645,"runtime_dependencies":[{"full_name":"oniguruma","declared_directly":true},{"full_name":"transitive","declared_directly":false}]}]}],"casks":[{"token":"firefox","desc":"Web browser","homepage":"https://www.mozilla.org/firefox/","version":"999.0","installed":"128.0","installed_time":1704164645}]}'
  exit 0
fi
`

func testHomebrewConfig() *core.Config {
	config := core.DefaultConfig()
	config.Tools.Homebrew.CellarPaths = nil
	config.Tools.Homebrew.ShouldTrackCasks = true
	return config
}

func initializedHomebrewMonitor(t *testing.T, config *core.Config) *HomebrewMonitor {
	t.Helper()

	monitor := NewHomebrewMonitor().(*HomebrewMonitor)
	if err := monitor.Initialize(config); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return monitor
}

func installedHomebrewPackages(t *testing.T, monitor *HomebrewMonitor) []*core.PackageInfo {
	t.Helper()

	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatalf("GetInstalledPackages failed: %v", err)
	}
	return packages
}

func assertDetectedHomebrewPackages(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	if len(packages) != 2 {
		t.Fatalf("Expected formula and cask packages, got %#v", packages)
	}
	byName := packagesByName(packages)
	assertDetectedJQPackage(t, byName["jq"])
	assertDetectedFirefoxPackage(t, byName["firefox"])
}

func packagesByName(packages []*core.PackageInfo) map[string]*core.PackageInfo {
	byName := make(map[string]*core.PackageInfo)
	for _, pkg := range packages {
		byName[pkg.Name] = pkg
	}
	return byName
}

func assertDetectedJQPackage(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	hasJQVersion := pkg.Version == "1.7.1"
	hasJQTool := pkg.Tool == core.ToolHomebrew
	hasJQPackage := hasJQVersion && hasJQTool
	if !hasJQPackage {
		t.Fatalf("Unexpected jq package: %#v", pkg)
	}
	if !slices.Equal(pkg.Dependencies, []string{"oniguruma"}) {
		t.Fatalf("Unexpected jq dependencies: %#v", pkg.Dependencies)
	}
	metadataLost := pkg.Description != "JSON processor" || pkg.Homepage != "https://jqlang.org/"
	if metadataLost {
		t.Fatalf("jq project metadata = %#v", pkg)
	}
}

func assertDetectedFirefoxPackage(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	if pkg.Tool != homebrewCaskTool {
		t.Fatalf("Unexpected firefox package: %#v", pkg)
	}
	metadataLost := pkg.Description != "Web browser" || pkg.Homepage != "https://www.mozilla.org/firefox/"
	if metadataLost {
		t.Fatalf("firefox project metadata = %#v", pkg)
	}
	if pkg.Version != "128.0" {
		t.Fatalf("firefox installed version = %q", pkg.Version)
	}
}

func TestHomebrewPrefersMetadataWhenListsAlsoSucceed(t *testing.T) {
	script := fakeHomebrewInfoScript + fakeHomebrewListScript
	script = strings.Replace(script, "exit 2\n", "", 1)
	prependFakeCommand(t, homebrewCommandName, script)
	monitor := initializedHomebrewMonitor(t, testHomebrewConfig())
	packages := installedHomebrewPackages(t, monitor)
	if packages[0].Description != "JSON processor" {
		t.Fatalf("metadata bypassed by list: %#v", packages[0])
	}
}

func TestHomebrewCaskReportsKnownEmptyDependencies(t *testing.T) {
	var cask homebrewCask
	data := []byte(`{"token":"app","depends_on":{}}`)
	if err := json.Unmarshal(data, &cask); err != nil {
		t.Fatal(err)
	}
	pkg := cask.packageInfo()
	if pkg.Dependencies == nil {
		t.Fatal("known empty dependencies would restore removed relationships during merging")
	}
}

func TestHomebrewDoesNotAssumeUnmarkedDependenciesAreDirect(t *testing.T) {
	var installation homebrewInstallation
	data := []byte(`{"runtime_dependencies":[{"full_name":"unconfirmed"}]}`)
	if err := json.Unmarshal(data, &installation); err != nil {
		t.Fatal(err)
	}
	if got := installation.dependencies(); got != nil {
		t.Fatalf("unconfirmed dependency shown as direct: %v", got)
	}
}

func TestHomebrewCaskSkipsDependenciesFromDifferentVersion(t *testing.T) {
	cask := homebrewCask{
		Version: "2.0", Installed: "1.0",
		DependsOn: &homebrewCaskDependencies{Formula: []string{"new-dependency"}},
	}
	pkg := cask.packageInfo()
	if pkg.Dependencies != nil {
		t.Fatalf("new definition attributed to old installation: %v", pkg.Dependencies)
	}
}

func TestHomebrewRetainsInstalledPackagesMissingFromMetadata(t *testing.T) {
	lists := strings.Replace(fakeHomebrewListScript, "jq 1.7.1\\n", "jq 1.7.1\\norphan 2.0\\n", 1)
	metadata := fakeHomebrewMetadataScript
	prependFakeCommand(t, homebrewCommandName, metadata+lists)
	monitor := initializedHomebrewMonitor(t, testHomebrewConfig())
	packages := packagesByName(installedHomebrewPackages(t, monitor))
	orphan := packages["orphan"]
	if orphan == nil {
		t.Fatal("installed package missing metadata was lost from the authoritative scan")
	}
	if orphan.Version != "2.0" {
		t.Fatalf("list-only version = %q", orphan.Version)
	}
}

func TestHomebrewRetainsInstalledListWhenMetadataIsEmpty(t *testing.T) {
	for _, value := range []string{"{}", "null"} {
		metadata := "#!/bin/sh\nif [ \"$1\" = \"info\" ]; then printf '%s\\n' '" + value + "'; exit 0; fi\n"
		prependFakeCommand(t, homebrewCommandName, metadata+fakeHomebrewListScript)
		monitor := initializedHomebrewMonitor(t, testHomebrewConfig())
		packages := installedHomebrewPackages(t, monitor)
		if len(packages) != 2 {
			t.Fatalf("empty metadata %q replaced installed list: %v", value, packages)
		}
	}
}

func TestHomebrewRequiresInstalledListBeforeReconciliation(t *testing.T) {
	prependFakeCommand(t, homebrewCommandName, fakeHomebrewMetadataScript+"exit 2\n")
	monitor := initializedHomebrewMonitor(t, testHomebrewConfig())
	if _, err := monitor.GetInstalledPackages(); err == nil {
		t.Fatal("metadata-only result was accepted as an exhaustive installed inventory")
	}
}

func TestHomebrewUsesFastInstalledPackageLists(t *testing.T) {
	prependFakeCommand(t, homebrewCommandName, fakeHomebrewListScript)
	t.Setenv("FAKE_BREW_PREFIX", t.TempDir())
	config := testHomebrewConfig()
	monitor := initializedHomebrewMonitor(t, config)
	packages := installedHomebrewPackages(t, monitor)
	assertFastHomebrewPackages(t, packages)
}

const fakeHomebrewListScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--formula" ] && [ "$3" = "--versions" ]; then
  printf 'jq 1.7.1\n'
  exit 0
fi
if [ "$1" = "list" ] && [ "$2" = "--cask" ] && [ "$3" = "--versions" ]; then
  printf 'firefox 128.0\n'
  exit 0
fi
exit 2
`

func assertFastHomebrewPackages(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	hasPackageCount := len(packages) == 2
	hasFormulaVersion := hasPackageCount && packages[0].Version == "1.7.1"
	hasCaskVersion := hasPackageCount && packages[1].Version == "128.0"
	hasExpectedPackages := hasFormulaVersion && hasCaskVersion
	if !hasExpectedPackages {
		t.Fatalf("installed packages = %#v", packages)
	}
}

func TestHomebrewRejectsInvalidInstalledInfo(t *testing.T) {
	prependFakeCommand(t, homebrewCommandName, fakeInvalidHomebrewInfoScript)
	t.Setenv("FAKE_BREW_PREFIX", t.TempDir())
	config := testHomebrewConfig()
	config.Tools.Homebrew.ShouldTrackCasks = false
	monitor := initializedHomebrewMonitor(t, config)

	isFormulaOnly := true
	if _, err := monitor.installedInfo(isFormulaOnly); err == nil {
		t.Fatal("installedInfo should reject invalid Homebrew JSON")
	}
}

const fakeInvalidHomebrewInfoScript = `#!/bin/sh
if [ "$1" = "info" ] && [ "$2" = "--json=v2" ] && [ "$3" = "--installed" ]; then
  printf 'not json\n'
  exit 0
fi
exit 2
`

func TestHomebrewPartialInventory(t *testing.T) {
	script := fakeHomebrewFormulaOnlyScript + fakeHomebrewMetadataScript
	script += fakeHomebrewCaskFailureScript + fakeHomebrewListScript
	prependFakeCommand(t, homebrewCommandName, script)
	monitor := initializedHomebrewMonitor(t, testHomebrewConfig())
	packages, err := monitor.GetInstalledPackages()
	if err == nil {
		t.Fatal("cask list failure was lost after formula enrichment")
	}
	if len(packages) != 1 {
		t.Fatalf("formula inventory was discarded: %#v", packages)
	}
	assertDetectedJQPackage(t, packages[0])
}

const fakeHomebrewFormulaOnlyScript = `#!/bin/sh
if [ "$1" = "info" ] && [ "$4" != "--formula" ]; then
  exit 3
fi
`

const fakeHomebrewCaskFailureScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--cask" ]; then
  exit 2
fi
`
