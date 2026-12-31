package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/dx"
	"github.com/yowainwright/diu/internal/storage"
)

func TestScanPackagesDiscoversExecutables(t *testing.T) {
	config := setupTestHomeConfig(t)
	binDir := configureExecutableInventoryScan(t, config)

	output := captureStderr(t, func() {
		if err := scanPackages(&command{}, nil); err != nil {
			t.Fatalf("scanPackages failed: %v", err)
		}
	})
	if !strings.Contains(output, "1 packages scanned") {
		t.Fatalf("Unexpected scan output: %q", output)
	}
	assertScannedExecutablePackage(t, config, binDir)
}

func TestInventoryScopesRespectManagerCoverage(t *testing.T) {
	for _, test := range inventoryScopeCases() {
		config := core.DefaultConfig()
		config.Tools.Homebrew.ShouldTrackCasks = test.shouldTrackCasks
		config.Tools.NPM.ShouldTrackGlobalOnly = test.shouldTrackGlobalOnly
		if got := inventoryScopes(test.tool, config); !slices.Equal(got, test.want) {
			t.Fatalf("inventoryScopes(%s) = %v, want %v", test.tool, got, test.want)
		}
	}
}

type inventoryScopeCase struct {
	tool                  string
	shouldTrackCasks      bool
	shouldTrackGlobalOnly bool
	want                  []string
}

func inventoryScopeCases() []inventoryScopeCase {
	return []inventoryScopeCase{
		{core.ToolHomebrew, false, true, []string{core.ToolHomebrew}},
		{core.ToolHomebrew, true, true, []string{core.ToolHomebrew, homebrewCaskTool}},
		{core.ToolNPM, false, true, []string{core.ToolNPM}},
		{core.ToolNPM, false, false, nil},
		{core.ToolPoetry, false, true, nil},
		{core.ToolGo, false, true, []string{core.ToolGoBinary, core.ToolGo}},
		{core.ToolUV, false, true, []string{core.ToolUV}},
	}
}

func TestCommitPackageScanReconcilesOnlyCompletedScopes(t *testing.T) {
	store := newInventoryTestStore(t)
	updateTestPackage(t, store, &core.PackageInfo{Name: "gone", Tool: core.ToolHomebrew})
	updateTestPackage(t, store, &core.PackageInfo{Name: "keep", Tool: core.ToolNPM})
	scan := newInventoryScan()
	scan.complete([]string{core.ToolHomebrew})
	if err := commitPackageScan(store, nil, scan); err != nil {
		t.Fatal(err)
	}
	packages, err := store.AllPackages()
	if err != nil {
		t.Fatal(err)
	}
	hasReconciledPackages := len(packages[core.ToolHomebrew]) == 0 &&
		packages[core.ToolNPM]["keep"] != nil
	if !hasReconciledPackages {
		t.Fatalf("scan removed packages outside completed scopes: %#v", packages)
	}
}

func newInventoryTestStore(t *testing.T) *storage.JSONStorage {
	t.Helper()
	config := setupTestHomeConfig(t)
	store, err := storage.NewJSONStorage(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestStore(t, store) })
	return store
}

func TestCommitPackageScanReportsStorageFailure(t *testing.T) {
	config := setupTestHomeConfig(t)
	store, err := storage.NewJSONStorage(config)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestStore(t, store)
	if err := os.WriteFile(config.Storage.JSONFile, []byte("invalid JSON"), core.PrivateFileMode); err != nil {
		t.Fatal(err)
	}
	err = commitPackageScan(store, nil, newInventoryScan())
	hasStorageFailure := err != nil && strings.Contains(err.Error(), "failed to apply package scan")
	if !hasStorageFailure {
		t.Fatalf("scan error = %v, want storage failure", err)
	}
}

func TestScanPackagesDoesNotInstallZshIntegration(t *testing.T) {
	config := setupTestHomeConfig(t)
	captureStderr(t, func() {
		if err := scanPackages(&command{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	assertShellIntegrationMissing(t, zshIntegrationPath(config))
}

func TestMergeExistingPackageMigratesLegacyGoUsage(t *testing.T) {
	legacy, lastUsed := legacyGoPackageFixture()
	inventory := legacyGoInventory(legacy)
	pkg := &core.PackageInfo{Name: "gopls", Tool: core.ToolGoBinary}

	mergeExistingPackage(inventory, pkg)
	assertLegacyGoUsageMigrated(t, pkg, legacy, lastUsed)
	assertGoInventoryScopes(t)
}

func TestMergePackageDetailsPreservesKnownMetadata(t *testing.T) {
	existing := &core.PackageInfo{
		Description: "JSON processor", Homepage: "https://jqlang.org/",
		Dependencies: []string{"oniguruma"},
	}
	pkg := &core.PackageInfo{}
	mergePackageDetails(pkg, existing)
	metadataLost := pkg.Description != "JSON processor" || pkg.Homepage != "https://jqlang.org/"
	if metadataLost {
		t.Fatalf("project metadata lost: %#v", pkg)
	}
	if !slices.Equal(pkg.Dependencies, []string{"oniguruma"}) {
		t.Fatalf("dependencies lost: %v", pkg.Dependencies)
	}
	pkg.Dependencies[0] = "changed"
	if existing.Dependencies[0] != "oniguruma" {
		t.Fatal("merged dependencies alias previous inventory")
	}
}

func TestMergePackageDetailsKeepsExplicitlyEmptyDependencies(t *testing.T) {
	pkg := &core.PackageInfo{Dependencies: []string{}}
	existing := &core.PackageInfo{Dependencies: []string{"removed"}}
	mergePackageDetails(pkg, existing)
	if len(pkg.Dependencies) != 0 {
		t.Fatalf("removed dependency restored: %v", pkg.Dependencies)
	}
}

func TestMergePackageDetailsDoesNotRestorePreviousVersionDependencies(t *testing.T) {
	pkg := &core.PackageInfo{Version: "2.0"}
	existing := &core.PackageInfo{Version: "1.0", Dependencies: []string{"removed"}}
	mergePackageDetails(pkg, existing)
	if pkg.Dependencies != nil {
		t.Fatalf("previous version relationships restored: %v", pkg.Dependencies)
	}
}

func TestMergeExistingPackageCombinesLegacyAndCurrentGoUsage(t *testing.T) {
	legacyUse := time.Now().Add(-time.Hour)
	currentUse := time.Now()
	inventory := map[string]map[string]*core.PackageInfo{
		core.ToolGo:       {"gopls": {Name: "gopls", UsageCount: 4, LastUsed: legacyUse}},
		core.ToolGoBinary: {"gopls": {Name: "gopls", UsageCount: 3, LastUsed: currentUse}},
	}
	pkg := &core.PackageInfo{Name: "gopls", Tool: core.ToolGoBinary}

	mergeExistingPackage(inventory, pkg)
	if pkg.UsageCount != 7 {
		t.Fatalf("usage count = %d, want 7", pkg.UsageCount)
	}
	if !pkg.LastUsed.Equal(currentUse) {
		t.Fatalf("last used = %s, want %s", pkg.LastUsed, currentUse)
	}
}

func TestMergeExistingPackageDoesNotRestoreUnknownCargoRoot(t *testing.T) {
	oldPath := filepath.Join(t.TempDir(), "bin", "rg")
	lastUsed := time.Now().Add(-time.Hour)
	for tool, want := range map[string]string{core.ToolCargo: "", core.ToolPipx: "", core.ToolGem: "", core.ToolNPM: ""} {
		t.Run(tool, func(t *testing.T) {
			existing := &core.PackageInfo{Name: "ripgrep", Tool: tool, Version: "1.0.0", Path: oldPath, UsageCount: 5, LastUsed: lastUsed}
			inventory := map[string]map[string]*core.PackageInfo{tool: {"ripgrep": existing}}
			pkg := &core.PackageInfo{Name: "ripgrep", Tool: tool, Version: "1.0.0"}
			mergeExistingPackage(inventory, pkg)
			if pkg.Path != want {
				t.Fatalf("path = %q, want %q", pkg.Path, want)
			}
			hasHistory := pkg.UsageCount == 5 && pkg.LastUsed.Equal(lastUsed)
			if !hasHistory {
				t.Fatalf("usage history lost: %#v", pkg)
			}
		})
	}
}

func TestPackageScannerDeduplicatesGoInventoryEntries(t *testing.T) {
	scanner := &packageScanner{
		scan:            newInventoryScan(),
		existing:        legacyAndCurrentGoInventory(),
		scannedPackages: make(map[string]*core.PackageInfo),
	}
	scanner.addPackage(&core.PackageInfo{Name: "gopls", Tool: core.ToolGoBinary})
	scanner.addPackage(&core.PackageInfo{Name: "gopls", Tool: core.ToolGoBinary, Path: "/go/bin/gopls"})

	if len(scanner.packages) != 1 {
		t.Fatalf("packages = %d, want 1", len(scanner.packages))
	}
	if scanner.packages[0].UsageCount != 7 {
		t.Fatalf("usage count = %d, want 7", scanner.packages[0].UsageCount)
	}
}

func TestMergeExistingPackageReusesUnchangedGoFingerprint(t *testing.T) {
	existing := &core.PackageInfo{
		Name: "gopls", Tool: core.ToolGoBinary, Path: "/go/bin/gopls",
		Fingerprint: "sha256", SizeBytes: 42, ModifiedAt: 123,
	}
	inventory := map[string]map[string]*core.PackageInfo{core.ToolGoBinary: {"gopls": existing}}
	pkg := &core.PackageInfo{
		Name: "gopls", Tool: core.ToolGoBinary, Path: existing.Path,
		SizeBytes: existing.SizeBytes, ModifiedAt: existing.ModifiedAt,
	}

	mergeExistingPackage(inventory, pkg)
	if pkg.Fingerprint != existing.Fingerprint {
		t.Fatalf("fingerprint = %q, want %q", pkg.Fingerprint, existing.Fingerprint)
	}
}

func TestPopulateGoBinaryFingerprintCachesFileSignature(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gopls")
	writeExecutableForTest(t, path, "#!/bin/sh\nexit 0\n")
	pkg := &core.PackageInfo{Name: "gopls", Tool: core.ToolGoBinary, Path: path}
	if err := populateGoBinaryFingerprint(pkg); err != nil {
		t.Fatalf("populateGoBinaryFingerprint failed: %v", err)
	}
	assertGoBinaryFingerprintSignature(t, pkg)
	assertGoBinaryFingerprintCached(t, pkg)
}

func TestPopulateGoBinaryFingerprintRejectsMissingBinary(t *testing.T) {
	pkg := &core.PackageInfo{Name: "missing", Tool: core.ToolGoBinary, Path: filepath.Join(t.TempDir(), "missing")}
	if err := populateGoBinaryFingerprint(pkg); err == nil {
		t.Fatal("missing Go binary was fingerprinted")
	}
}

func TestPackageScannerReportsGoFingerprintFailure(t *testing.T) {
	var warnings bytes.Buffer
	activity := dx.NewOut(io.Discard, &warnings, nil).StartActivity("scan")
	defer activity.Stop()
	scanner := &packageScanner{activity: activity}
	pkg := &core.PackageInfo{Tool: core.ToolGoBinary, Path: filepath.Join(t.TempDir(), "missing"), ModifiedAt: 123}
	scanner.prepareGoFingerprint(pkg)
	if pkg.Fingerprint != "" {
		t.Fatalf("missing binary received fingerprint %q", pkg.Fingerprint)
	}
	if !strings.Contains(warnings.String(), "failed to fingerprint Go binary") {
		t.Fatalf("missing fingerprint warning: %q", warnings.String())
	}
}

func TestInventoryScopesSkipIncompleteNPMScan(t *testing.T) {
	config := core.DefaultConfig()
	config.Tools.NPM.ShouldTrackGlobalOnly = false
	if scopes := inventoryScopes(core.ToolNPM, config); scopes != nil {
		t.Fatalf("npm inventory scopes = %#v", scopes)
	}
}

func TestScanPackagesAdditionalManagers(t *testing.T) {
	config := setupTestHomeConfig(t)
	configureAdditionalManagerScan(t, config)

	output := captureStderr(t, func() {
		if err := scanPackages(&command{}, nil); err != nil {
			t.Fatalf("scanPackages failed: %v", err)
		}
	})
	if !strings.Contains(output, "packages scanned") {
		t.Fatalf("Unexpected scan output: %q", output)
	}
	assertAdditionalManagerPackages(t, config)
}

func TestScanPackages(t *testing.T) {
	prepareScanPackagesConfig(t)

	output := captureStderr(t, func() {
		if err := scanPackages(&command{}, nil); err != nil {
			t.Fatalf("scanPackages failed: %v", err)
		}
	})

	if !strings.Contains(output, "packages scanned") {
		t.Fatalf("Expected 'packages scanned' message, got: %q", output)
	}
}

func prepareScanPackagesConfig(t *testing.T) {
	t.Helper()

	config := setupTestHomeConfig(t)
	t.Setenv("PATH", t.TempDir())
	binDir := filepath.Join(t.TempDir(), "bin")
	createBinDir(t, binDir)
	writeExecutableForTest(t, filepath.Join(binDir, "jq"), "#!/bin/bash\nexit 0\n")
	saveScanPackagesConfig(t, config, binDir)
}

func createBinDir(t *testing.T, binDir string) {
	t.Helper()

	if err := os.MkdirAll(binDir, core.OwnerDirectoryMode); err != nil {
		t.Fatalf("Failed to create bin dir: %v", err)
	}
}

func saveScanPackagesConfig(t *testing.T, config *core.Config, binDir string) {
	t.Helper()

	config.Monitoring.Filesystem.WatchPaths = map[string][]string{
		core.ToolHomebrew: {binDir},
	}
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew}
	config.Tools.Go.GoBin = filepath.Join(t.TempDir(), "missing")
	if err := config.Save(); err != nil {
		t.Fatalf("Failed to save config: %v", err)
	}
}

func TestScanPackagesNoEnabledTools(t *testing.T) {
	setupTestHomeConfig(t)
	out := captureStderr(t, func() {
		if err := scanPackages(&command{}, nil); err != nil {
			t.Fatalf("scanPackages failed: %v", err)
		}
	})
	if !strings.Contains(out, "packages scanned") {
		t.Fatalf("expected 'packages scanned' message, got: %q", out)
	}
}

func configureExecutableInventoryScan(t *testing.T, config *core.Config) string {
	t.Helper()

	t.Setenv("PATH", t.TempDir())

	binDir := executableInventoryScanBinDir(t)
	saveExecutableInventoryScanConfig(t, config, binDir)
	return binDir
}

func executableInventoryScanBinDir(t *testing.T) string {
	t.Helper()

	binDir := t.TempDir()
	writeExecutableForTest(t, filepath.Join(binDir, "jq"), "#!/bin/bash\nexit 0\n")
	if err := os.WriteFile(filepath.Join(binDir, "notes"), []byte("not executable"), core.PrivateFileMode); err != nil {
		t.Fatalf("Failed to write non-executable: %v", err)
	}
	writeExecutableForTest(t, filepath.Join(binDir, "brew"), "#!/bin/bash\nexit 0\n")
	return binDir
}

func saveExecutableInventoryScanConfig(t *testing.T, config *core.Config, binDir string) {
	t.Helper()

	config.Monitoring.Filesystem.WatchPaths = map[string][]string{
		core.ToolHomebrew: {binDir},
	}
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew}
	config.Tools.Go.GoBin = filepath.Join(t.TempDir(), "missing")
	if err := config.Save(); err != nil {
		t.Fatalf("Failed to save config: %v", err)
	}
}

func assertScannedExecutablePackage(t *testing.T, config *core.Config, binDir string) {
	t.Helper()

	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	pkg, err := store.GetPackage(core.ToolHomebrew, "jq")
	if err != nil {
		t.Fatalf("Expected scanned jq package: %v", err)
	}
	if pkg.Path != filepath.Join(binDir, "jq") {
		t.Fatalf("Package path = %s, want scanned executable path", pkg.Path)
	}
}

func legacyGoPackageFixture() (*core.PackageInfo, time.Time) {
	lastUsed := time.Now().Add(-time.Hour)
	return &core.PackageInfo{
		Name:       "gopls",
		Tool:       core.ToolGo,
		LastUsed:   lastUsed,
		UsageCount: 12,
	}, lastUsed
}

func legacyGoInventory(legacy *core.PackageInfo) map[string]map[string]*core.PackageInfo {
	return map[string]map[string]*core.PackageInfo{
		core.ToolGo: {"gopls": legacy},
	}
}

func assertLegacyGoUsageMigrated(t *testing.T, pkg, legacy *core.PackageInfo, lastUsed time.Time) {
	t.Helper()

	legacyUsageMigrated := pkg.UsageCount == legacy.UsageCount
	legacyTimeMigrated := pkg.LastUsed.Equal(lastUsed)
	legacyMetadataMigrated := legacyUsageMigrated && legacyTimeMigrated
	if !legacyMetadataMigrated {
		t.Fatalf("migrated package = %#v", pkg)
	}
}

func assertGoInventoryScopes(t *testing.T) {
	t.Helper()

	scopes := inventoryScopes(core.ToolGo, core.DefaultConfig())
	hasGoScope := slices.Contains(scopes, core.ToolGo)
	hasGoBinaryScope := slices.Contains(scopes, core.ToolGoBinary)
	hasGoScopes := hasGoScope && hasGoBinaryScope
	if !hasGoScopes {
		t.Fatalf("Go inventory scopes = %#v", scopes)
	}
}

func assertGoBinaryFingerprintSignature(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	hasFingerprint := pkg.Fingerprint != ""
	hasSize := pkg.SizeBytes != 0
	hasModifiedAt := pkg.ModifiedAt != 0
	hasSignature := hasFingerprint && hasSize && hasModifiedAt
	if !hasSignature {
		t.Fatalf("fingerprinted package = %#v", pkg)
	}
}

func assertGoBinaryFingerprintCached(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	originalFingerprint := pkg.Fingerprint
	if err := populateGoBinaryFingerprint(pkg); err != nil {
		t.Fatalf("cached populateGoBinaryFingerprint failed: %v", err)
	}
	if pkg.Fingerprint != originalFingerprint {
		t.Fatalf("fingerprint changed: %q", pkg.Fingerprint)
	}
}

func legacyAndCurrentGoInventory() map[string]map[string]*core.PackageInfo {
	return map[string]map[string]*core.PackageInfo{
		core.ToolGo:       {"gopls": {Name: "gopls", UsageCount: 4}},
		core.ToolGoBinary: {"gopls": {Name: "gopls", UsageCount: 3}},
	}
}

func configureAdditionalManagerScan(t *testing.T, config *core.Config) {
	t.Helper()

	t.Setenv("PATH", t.TempDir())
	restoreExecutablePathDeps(t)
	prependAdditionalManagerCommands(t)
	config.Monitoring.EnabledTools = []string{core.ToolPNPM, core.ToolBun, core.ToolPip, core.ToolUV, core.ToolPoetry}
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{}
	if err := config.Save(); err != nil {
		t.Fatalf("Failed to save config: %v", err)
	}
}

func prependAdditionalManagerCommands(t *testing.T) {
	t.Helper()

	prependFakeCommand(t, pnpmCommandName, fakePNPMScanScript)
	prependFakeCommand(t, bunCommandName, fakeBunScanScript)
	prependFakeCommand(t, "pip3", fakePipScanScript)
	prependFakeCommand(t, uvCommandName, fakeUVScanScript)
	prependFakeCommand(t, "poetry", "#!/bin/sh\nexit 0\n")
}

const fakePNPMScanScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "-g" ] && [ "$3" = "--depth=0" ] && [ "$4" = "--json" ]; then
  printf '[{"dependencies":{"tsx":{"version":"4.19.0"}}}]\n'
  exit 0
fi
exit 2
`

const fakeBunScanScript = `#!/bin/sh
if [ "$1" = "pm" ] && [ "$2" = "ls" ] && [ "$3" = "-g" ] && [ "$4" = "--json" ]; then
  printf '{"dependencies":{"prettier":{"version":"3.3.0"}}}\n'
  exit 0
fi
exit 2
`

const fakePipScanScript = `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "--format=json" ]; then
  printf '[{"name":"requests","version":"2.32.0"}]\n'
  exit 0
fi
exit 2
`

const fakeUVScanScript = `#!/bin/sh
if [ "$1" = "tool" ] && [ "$2" = "list" ]; then
  printf 'ruff 0.5.0\n'
  exit 0
fi
exit 2
`

func assertAdditionalManagerPackages(t *testing.T, config *core.Config) {
	t.Helper()

	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	for _, want := range []struct {
		tool string
		name string
	}{
		{core.ToolPNPM, "tsx"},
		{core.ToolBun, "prettier"},
		{core.ToolPip, "requests"},
		{core.ToolUV, "ruff"},
	} {
		if _, err := store.GetPackage(want.tool, want.name); err != nil {
			t.Fatalf("Expected scanned package %s/%s: %v", want.tool, want.name, err)
		}
	}
}

var configuredMonitorTools = []string{
	core.ToolHomebrew,
	core.ToolNPM,
	core.ToolPNPM,
	core.ToolBun,
	core.ToolGo,
	core.ToolPip,
	core.ToolUV,
	core.ToolPoetry,
}

func TestCopyPackageInfoPreservesEmptyDependencies(t *testing.T) {
	pkg := &core.PackageInfo{Dependencies: []string{}}
	if copyPackageInfo(pkg).Dependencies == nil {
		t.Fatal("lost known empty list")
	}
}

func TestMergePackageDetailsSameInstall(t *testing.T) {
	for _, tool := range []string{core.ToolCargo, core.ToolPipx, core.ToolGem, core.ToolKrew} {
		pkg := &core.PackageInfo{Tool: tool, Version: "1", Path: "/here"}
		old := &core.PackageInfo{Tool: tool, Version: "1", Path: "/here", Description: "CLI"}
		mergePackageDetails(pkg, old)
		if pkg.Description != "CLI" {
			t.Fatalf("%s lost metadata", tool)
		}
	}
}

func TestRuntimeOwnerScan(t *testing.T) {
	config, root, js := runtimeScanFixture(t)
	store := newInventoryTestStore(t)
	previousDeps := []string{"homebrew/node@20", "another-js-package"}
	previous := &core.PackageInfo{Tool: core.ToolNPM, Name: "cli", Path: js, Dependencies: previousDeps}
	updateTestPackage(t, store, previous)
	rescanRuntimeInventory(t, config, store, root, js)
	assertRuntimeDependencies(t, store)
}

func rescanRuntimeInventory(t *testing.T, config *core.Config, store *storage.JSONStorage, root, js string) {
	t.Helper()
	scanner, err := newPackageScanner(config, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodePath := filepath.Join(root, "node")
	node := &core.PackageInfo{Tool: core.ToolHomebrew, Name: "node", Version: "1", Path: nodePath}
	current := &core.PackageInfo{Tool: core.ToolNPM, Name: "cli", Path: js}
	scanner.addPackage(node)
	scanner.addPackage(current)
	scanner.scanExecutables()
	if err := commitPackageScan(store, scanner.packages, scanner.scan); err != nil {
		t.Fatal(err)
	}
}

func assertRuntimeDependencies(t *testing.T, store storage.Storage) {
	t.Helper()
	pkg, err := store.GetPackage(core.ToolNPM, "cli")
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"another-js-package", "homebrew/node"}
	if !slices.Equal(pkg.Dependencies, expected) {
		t.Fatalf("dependencies after rescan = %v", pkg.Dependencies)
	}
}

type coverageCounts struct{ total, described, requires, empty, unknown int }

func TestScanGlobalToolCoverage(t *testing.T) {
	config := setupTestHomeConfig(t)
	config.Monitoring.EnabledTools = core.DefaultConfig().Monitoring.EnabledTools
	config.Tools.Homebrew.ShouldTrackCasks = true
	config.Tools.Go.GoBin = executableFixtureDir(t, "unreleased")
	installCoverageGo(t, config.Tools.Go.GoBin)
	installCoverageManagers(t)
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	scanCoverage(t, config)
	recordCoverageUsage(t, config)
	removeCoverageMetadata(t)
	scanCoverage(t, config)
	assertCoverageHistory(t, config)
}

func installCoverageManagers(t *testing.T) {
	t.Helper()
	t.Setenv("PNPM_HOME", t.TempDir())
	t.Setenv("BUN_INSTALL", t.TempDir())
	t.Setenv("UV_TOOL_BIN_DIR", t.TempDir())
	brewRootFixture(t)
	installCoverageBrew(t)
	installCoverageNode(t)
	installCoveragePython(t)
	installCoverageGems(t)
	_, root := krewExecutableFixture(t)
	receipt := `{"metadata":{"name":"ctx"},"spec":{"version":"v1.2.3","shortDescription":"Switch context"}}`
	writeCoverageFile(t, filepath.Join(root, "receipts", "ctx.yaml"), receipt)
	_, cargo := cargoExecutableFixture(t)
	installCoverageCrate(t, cargo)
}

func installCoverageBrew(t *testing.T) {
	t.Helper()
	info := strings.Replace(removalInfo, `"name":"jq"`, `"name":"jq","desc":"JSON processor"`, 1)
	casks := `"casks":[{"token":"app","installed":"1","desc":"App","depends_on":{}}]`
	t.Setenv("BREW_INFO", strings.Replace(info, `"casks":[]`, casks, 1))
	prependFakeCommand(t, "brew", `#!/bin/sh
if [ "$2" = --cask ]; then
 [ "$SECOND_SCAN" = 1 ] && exit 2
 printf 'app 1\nother 1\n'
 exit 0
fi
`+removalBrew)
}

func installCoverageNode(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"npm", "pnpm", "bun"} {
		root := t.TempDir()
		t.Setenv("FIXTURE_"+tool, root)
		dir := filepath.Join(root, "cli")
		writeCoverageFile(t, filepath.Join(dir, "package.json"), `{"name":"cli","version":"1","description":"Tool"}`)
		script := `#!/bin/sh
case "$1" in
 list|pm) echo '{"dependencies":{"cli":{"version":"1","path":"` + dir + `"},"other":{"version":"1"}}}';;
 *) exit 2;;
esac
`
		prependFakeCommand(t, tool, script)
	}
}

func installCoveragePython(t *testing.T) {
	t.Helper()
	_, px := pipxExecutableFixture(t)
	t.Setenv("FIXTURE_PX", px)
	metadata := "lib/python3.12/site-packages/pkg.dist-info/METADATA"
	writeCoverageFile(t, filepath.Join(px, "venvs", "px-tools", metadata), "Name: px-tools\nVersion: 1.0.0\nSummary: Tools\n\n")
	uv := t.TempDir()
	writeCoverageFile(t, filepath.Join(uv, "ruff", metadata), "Name: ruff\nVersion: 1\nSummary: Lint\n\n")
	t.Setenv("UV_TOOLS", uv)
	prependFakeCommand(t, "uv", `#!/bin/sh
if [ "$2" = dir ]; then echo "$UV_TOOLS"; else printf 'ruff v1\nother v2\n'; fi
`)
	prependFakeCommand(t, "poetry", "#!/bin/sh\nexit 0\n")
	installCoveragePip(t)
}

func installCoveragePip(t *testing.T) {
	t.Helper()
	prependFakeCommand(t, "pip3", `#!/bin/sh
case "$1" in
 list) echo '[{"name":"rich","version":"1"},{"name":"other","version":"2"}]';;
 inspect) [ "$SECOND_SCAN" = 1 ] && exit 2; echo '{"version":"1","installed":[{"metadata":{"name":"rich","version":"1","summary":"Text"}}]}';;
 show) printf 'Name: rich\nVersion: 1\nRequires: other\n';;
esac
`)
}

const coverageCrateReceipt = `{
  "installs": {
    "ripgrep 14.1.1 (registry+https://github.com/rust-lang/crates.io-index)": {
      "bins": ["rg"]
    }
  }
}`

func installCoverageCrate(t *testing.T, root string) {
	t.Helper()
	t.Setenv("CARGO_HOME", root)
	writeCoverageFile(t, filepath.Join(root, ".crates2.json"), coverageCrateReceipt)
	writeCoverageFile(t, filepath.Join(root, "registry/src/index.crates.io-1949cf8c6b5b557f/ripgrep-14.1.1/Cargo.toml"), "[package]")
	prependFakeCommand(t, "cargo", `#!/bin/sh
if [ "$1" = metadata ]; then
 [ "$SECOND_SCAN" = 1 ] && exit 2
 echo '{"packages":[{"name":"ripgrep","version":"14.1.1","description":"Search"}]}'
else
 printf 'ripgrep v14.1.1:\n    rg\ncli-tools v1.2.3:\n    tool-one\n    tool-two\n'
fi
`)
}

func writeCoverageFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func scanCoverage(t *testing.T, config *core.Config) {
	t.Helper()
	activity := cliOutput().StartActivity("Scanning")
	defer activity.Stop()
	if _, err := scanInventory(config, activity); err != nil {
		t.Fatal(err)
	}
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	rows, err := store.AllPackages()
	if err != nil {
		t.Fatal(err)
	}
	for tool, want := range coverageExpected() {
		got := countCoverage(rows[tool])
		if got != want {
			t.Errorf("%s totals %+v want %+v", tool, got, want)
		}
	}
}

func coverageExpected() map[string]coverageCounts {
	return map[string]coverageCounts{
		core.ToolHomebrew: {3, 1, 1, 2, 0}, homebrewCaskTool: {2, 1, 0, 1, 1},
		core.ToolNPM: {2, 1, 0, 0, 2}, core.ToolPNPM: {2, 1, 0, 0, 2}, core.ToolBun: {2, 1, 0, 0, 2},
		core.ToolPip: {2, 1, 1, 0, 1}, core.ToolPipx: {2, 1, 0, 0, 2}, core.ToolUV: {2, 1, 0, 0, 2},
		core.ToolPoetry: {}, core.ToolGem: {2, 1, 0, 0, 2}, core.ToolCargo: {2, 1, 0, 0, 2},
		core.ToolGoBinary: {2, 1, 0, 0, 2}, core.ToolKrew: {5, 1, 0, 0, 5},
	}
}

func countCoverage(rows map[string]*core.PackageInfo) coverageCounts {
	count := coverageCounts{total: len(rows)}
	for _, pkg := range rows {
		if pkg.Description != "" {
			count.described++
		}
		switch {
		case pkg.Dependencies == nil:
			count.unknown++
		case len(pkg.Dependencies) == 0:
			count.empty++
		default:
			count.requires++
		}
	}
	return count
}

func assertCoverageHistory(t *testing.T, config *core.Config) {
	t.Helper()
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	pkg, err := store.GetPackage(core.ToolHomebrew, "jq")
	if err != nil {
		t.Fatal(err)
	}
	if pkg.UsageCount != 7 {
		t.Fatalf("usage=%d", pkg.UsageCount)
	}
	if err := confirmRemoval(pkg, ""); err == nil {
		t.Fatal("cached results authorized removal")
	}
}

func recordCoverageUsage(t *testing.T, config *core.Config) {
	store := openTestStore(t, config)
	pkg, err := store.GetPackage(core.ToolHomebrew, "jq")
	if err != nil {
		t.Fatal(err)
	}
	pkg.UsageCount = 7
	updateTestPackage(t, store, pkg)
	closeTestStore(t, store)

}

func runtimeScanFixture(t *testing.T) (*core.Config, string, string) {
	t.Helper()
	config, _ := configuredExecutableDiscovery(t)
	root := brewRootFixture(t)
	bin := brewNodeFixture(t, root)
	t.Setenv("PATH", bin)
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew, core.ToolNPM}
	js := t.TempDir()
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolHomebrew: {bin}, core.ToolNPM: {js}}
	writeExecutableForTest(t, filepath.Join(js, "cli"), "#!/usr/bin/env node\n")
	return config, root, js
}

func installCoverageGems(t *testing.T) {
	t.Helper()
	gemExecutableFixture(t)
	snapshot := os.Getenv("DIU_GEM_JSON")
	other := strings.SplitN(snapshot, "[", 2)[1]
	other = strings.ReplaceAll(other, "cli-tools", "second-tool")
	other = strings.ReplaceAll(other, "gem-", "another-")
	snapshot = strings.TrimSuffix(snapshot, "]}") + "," + other
	snapshot = strings.Replace(snapshot, `"name":"cli-tools"`, `"name":"cli-tools","summary":"Tools"`, 1)
	t.Setenv("DIU_GEM_JSON", snapshot)
}

func removeCoverageMetadata(t *testing.T) {
	t.Helper()
	t.Setenv("SECOND_SCAN", "1")
	t.Setenv("BREW_INFO", "{}")
	t.Setenv("DIU_GEM_JSON", strings.Replace(os.Getenv("DIU_GEM_JSON"), `"summary":"Tools",`, "", 1))
	for _, tool := range []string{"npm", "pnpm", "bun"} {
		path := filepath.Join(os.Getenv("FIXTURE_"+tool), "cli", "package.json")
		writeCoverageFile(t, path, `{"name":"cli","version":"1"}`)
	}
	writeCoverageFile(t, filepath.Join(os.Getenv("KREW_ROOT"), "receipts", "ctx.yaml"), "{}")
	metadata := "lib/python3.12/site-packages/pkg.dist-info/METADATA"
	writeCoverageFile(t, filepath.Join(os.Getenv("FIXTURE_PX"), "venvs", "px-tools", metadata), "")
	writeCoverageFile(t, filepath.Join(os.Getenv("UV_TOOLS"), "ruff", metadata), "")
}

func installCoverageGo(t *testing.T, bin string) {
	t.Helper()
	root := t.TempDir()
	module := filepath.Join(root, "vendor", "example.org", "tool")
	writeCoverageFile(t, filepath.Join(root, "go.mod"), "module example.org/app\ngo 1.24\nrequire example.org/tool v1.0.0\n")
	writeCoverageFile(t, filepath.Join(root, "vendor", "modules.txt"), "# example.org/tool v1.0.0\n## explicit; go 1.24\nexample.org/tool\n")
	writeCoverageFile(t, filepath.Join(module, "main.go"), "// Format code. More.\npackage main\nfunc main() {}\n")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-mod=vendor", "-o", filepath.Join(bin, "renamed"), "example.org/tool")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SOURCE_DIR", module)
	prependFakeCommand(t, "go", `#!/bin/sh
[ "$SECOND_SCAN" = 1 ] && exit 2
printf '{"Path":"example.org/tool","Version":"v1.0.0","Dir":"%s"}' "$SOURCE_DIR"
`)
}
