package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/dx"
	"github.com/yowainwright/diu/internal/safefs"
)

func TestRunUninstallUsesPlannedArguments(t *testing.T) {
	cases := append([]uninstallPlanCase{}, uninstallPlanCases...)
	cask := uninstallPlanCase{
		name: "homebrew cask", pkg: &core.PackageInfo{Name: "vlc", Tool: homebrewCaskTool},
		want: []string{homebrewCommandName, uninstallSubcommand, homebrewCaskFlag, "vlc"},
	}
	cases = append(cases, cask)
	for _, test := range cases {
		if test.pkg.Tool == core.ToolGo {
			continue
		}
		t.Run(test.name, func(t *testing.T) { assertUninstallArguments(t, test) })
	}
}

func assertUninstallArguments(t *testing.T, test uninstallPlanCase) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arguments")
	t.Setenv("DIU_TEST_UNINSTALL_ARGUMENTS", path)
	t.Setenv("PATH", t.TempDir())
	prependFakeCommand(t, test.want[0], "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$DIU_TEST_UNINSTALL_ARGUMENTS\"\n")
	if err := runUninstall(test.pkg); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(test.want[1:], "\n") + "\n"
	assertFileContents(t, path, want)
}

func TestRunUninstallRejectsInvalidNamesBeforeStartingManagers(t *testing.T) {
	tools := []string{core.ToolHomebrew, homebrewCaskTool, core.ToolNPM, core.ToolPNPM, core.ToolBun, core.ToolPip, core.ToolUV, core.ToolCargo, core.ToolPipx, core.ToolGem}
	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "started")
			t.Setenv("DIU_TEST_UNINSTALL_STARTED", path)
			t.Setenv("PATH", t.TempDir())
			writeUninstallManagerFixtures(t)
			if err := runUninstall(&core.PackageInfo{Name: "--help", Tool: tool}); err == nil {
				t.Fatal("invalid package name was accepted")
			}
			assertFileMissing(t, path)
		})
	}
}

func writeUninstallManagerFixtures(t *testing.T) {
	t.Helper()
	for _, name := range []string{homebrewCommandName, npmCommandName, pnpmCommandName, bunCommandName, pip3CommandName, uvCommandName, core.ToolCargo, core.ToolPipx, core.ToolGem} {
		prependFakeCommand(t, name, "#!/bin/sh\nprintf started > \"$DIU_TEST_UNINSTALL_STARTED\"\n")
	}
}

func TestRunUninstallPreservesManagerExitCode(t *testing.T) {
	prependFakeCommand(t, npmCommandName, "#!/bin/sh\nexit 7\n")
	err := runUninstall(&core.PackageInfo{Name: "typescript", Tool: core.ToolNPM})
	var commandErr *dx.CommandError
	hasManagerError := errors.As(err, &commandErr) && commandErr.Code == 7
	if !hasManagerError {
		t.Fatalf("uninstall error = %v, want manager exit code 7", err)
	}
}

func TestDeletePackageStateErrorPreservesDeleteFailure(t *testing.T) {
	deleteErr := errors.New("delete failed")
	for _, closeErr := range []error{nil, os.ErrPermission} {
		err := deletePackageStateError(deleteErr, closeErr)
		if !errors.Is(err, deleteErr) {
			t.Fatalf("delete error was lost: %v", err)
		}
		hasMissingCloseError := closeErr != nil && !strings.Contains(err.Error(), closeErr.Error())
		if hasMissingCloseError {
			t.Fatalf("close failure was lost: %v", err)
		}
	}
}

func TestListPackagesEmpty(t *testing.T) {
	setupTestHomeConfig(t)

	output := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t), nil); err != nil {
			t.Fatalf("listPackages failed: %v", err)
		}
	})

	if !strings.Contains(output, "No packages tracked") {
		t.Fatalf("Expected 'No packages tracked', got: %q", output)
	}
}

func TestListPackagesWithData(t *testing.T) {
	config := setupTestHomeConfig(t)
	addListedPackage(t, config, &core.PackageInfo{
		Name:       "jq",
		Tool:       core.ToolHomebrew,
		Version:    "1.7",
		UsageCount: 5,
		LastUsed:   time.Now(),
		Path:       "/usr/local/bin/jq",
	})

	output := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t), nil); err != nil {
			t.Fatalf("listPackages failed: %v", err)
		}
	})

	if !strings.Contains(output, "Tracked Packages") {
		t.Fatalf("Expected 'Tracked Packages', got: %q", output)
	}
	if !strings.Contains(output, "jq") {
		t.Fatalf("Expected 'jq' in output, got: %q", output)
	}
}

func addListedPackage(t *testing.T, config *core.Config, pkg *core.PackageInfo) {
	t.Helper()

	store := openTestStore(t, config)
	updateTestPackage(t, store, pkg)
	closeTestStore(t, store)
}

func TestListPackagesWithToolFilter(t *testing.T) {
	config := setupTestHomeConfig(t)
	addFilteredPackages(t, config)

	output := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t, "--tool", "homebrew"), nil); err != nil {
			t.Fatalf("listPackages with tool filter failed: %v", err)
		}
	})

	assertFilteredPackageOutput(t, output)
}

func addFilteredPackages(t *testing.T, config *core.Config) {
	t.Helper()

	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name:       "jq",
		Tool:       core.ToolHomebrew,
		UsageCount: 5,
		LastUsed:   time.Now(),
	})
	updateTestPackage(t, store, &core.PackageInfo{
		Name:       "eslint",
		Tool:       core.ToolNPM,
		UsageCount: 3,
		LastUsed:   time.Now(),
	})
	closeTestStore(t, store)
}

func assertFilteredPackageOutput(t *testing.T, output string) {
	t.Helper()

	if !strings.Contains(output, "jq") {
		t.Fatalf("Expected 'jq' for homebrew filter, got: %q", output)
	}
	if strings.Contains(output, "eslint") {
		t.Fatalf("Should not include npm packages when filtered by homebrew, got: %q", output)
	}
}

func TestListPackagesUnusedFilter(t *testing.T) {
	config := setupTestHomeConfig(t)
	addUnusedFilterPackages(t, config)

	output := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t, "--unused", "30d"), nil); err != nil {
			t.Fatalf("listPackages with unused filter failed: %v", err)
		}
	})
	assertUnusedFilterOutput(t, output)
}

func addUnusedFilterPackages(t *testing.T, config *core.Config) {
	t.Helper()

	addListedPackage(t, config, oldHomebrewPackage())
	addListedPackage(t, config, recentHomebrewPackage())
}

func oldHomebrewPackage() *core.PackageInfo {
	lastUsed := time.Now().Add(-100 * 24 * time.Hour)
	return &core.PackageInfo{
		Name:       "old",
		Tool:       core.ToolHomebrew,
		UsageCount: 1,
		LastUsed:   lastUsed,
	}
}

func recentHomebrewPackage() *core.PackageInfo {
	return &core.PackageInfo{
		Name:       "recent",
		Tool:       core.ToolHomebrew,
		UsageCount: 5,
		LastUsed:   time.Now(),
	}
}

func assertUnusedFilterOutput(t *testing.T, output string) {
	t.Helper()

	if strings.Contains(output, "recent") {
		t.Fatalf("Recent package should not be in unused list, got: %q", output)
	}
	hasEmptyMessage := strings.Contains(output, "No unused packages found")
	hasOldPackage := strings.Contains(output, "old")
	hasExpectedOutput := hasEmptyMessage || hasOldPackage
	if !hasExpectedOutput {
		t.Fatalf("Expected old package in unused list or no unused message, got: %q", output)
	}
}

func TestListPackagesUnusedFilterInvalidDuration(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name:     "recent",
		Tool:     core.ToolHomebrew,
		LastUsed: time.Now(),
	})
	closeTestStore(t, store)

	err := listPackages(packagesCommandForTest(t, "--unused", "not-a-duration"), nil)
	if err == nil {
		t.Fatal("expected invalid duration error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("expected invalid duration error, got %v", err)
	}
}

func TestListPackagesUnusedFilterNoMatches(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name:     "recent",
		Tool:     core.ToolHomebrew,
		LastUsed: time.Now(),
	})
	closeTestStore(t, store)

	output := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t, "--unused", "30d"), nil); err != nil {
			t.Fatalf("listPackages with unused filter failed: %v", err)
		}
	})
	if !strings.Contains(output, "No unused packages found") {
		t.Fatalf("expected no unused packages message, got: %q", output)
	}
}

func TestCheckPackagesWithSearch(t *testing.T) {
	config := setupTestHomeConfig(t)
	addFilteredPackages(t, config)

	output := captureStdout(t, func() {
		if err := checkPackages(checkCommandForTest(t, "--search", "jq", "--format", "json"), nil); err != nil {
			t.Fatalf("checkPackages with search failed: %v", err)
		}
	})
	assertPackageSearchOutput(t, output)
}

func assertPackageSearchOutput(t *testing.T, output string) {
	t.Helper()

	var packages []core.PackageInfo
	if err := json.Unmarshal([]byte(output), &packages); err != nil {
		t.Fatalf("Failed to decode JSON output %q: %v", output, err)
	}
	if len(packages) != 1 {
		t.Fatalf("Expected 1 package matching 'jq', got %d", len(packages))
	}
	if packages[0].Name != "jq" {
		t.Fatalf("Expected 'jq', got: %s", packages[0].Name)
	}
}

func TestFormatLastUsed(t *testing.T) {
	tests := []struct {
		lastUsed time.Time
		want     string
	}{
		{time.Time{}, "never"},
		{time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), "2024-01-15"},
		{time.Date(2025, 12, 25, 10, 30, 0, 0, time.UTC), "2025-12-25"},
	}

	for _, tt := range tests {
		t.Run(tt.lastUsed.Format("2006-01-02"), func(t *testing.T) {
			got := formatLastUsed(tt.lastUsed)
			if got != tt.want {
				t.Fatalf("formatLastUsed(%v) = %q, want %q", tt.lastUsed, got, tt.want)
			}
		})
	}
}

func TestPrintPackageListJSON(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "ripgrep", Tool: core.ToolHomebrew, Version: "13.0"},
	}
	out := captureStdout(t, func() {
		if err := printPackageList(packages, formatJSON, nil); err != nil {
			t.Fatalf("printPackageList JSON failed: %v", err)
		}
	})
	if !strings.Contains(out, `"name": "ripgrep"`) {
		t.Fatalf("expected JSON name, got: %q", out)
	}
}

func TestPrintPackageListCSV(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "rip,grep", Tool: core.ToolHomebrew, Version: "13.0", UsageCount: 5},
	}
	out := captureStdout(t, func() {
		if err := printPackageList(packages, formatCSV, nil); err != nil {
			t.Fatalf("printPackageList CSV failed: %v", err)
		}
	})
	if !strings.Contains(out, "tool,name,version") {
		t.Fatalf("expected CSV header, got: %q", out)
	}
	if !strings.Contains(out, `"rip,grep"`) {
		t.Fatalf("expected package row, got: %q", out)
	}
}

func TestPrintPackageListCSVWriterError(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: strings.Repeat("x", 8192), Tool: core.ToolHomebrew, Version: "13.0", UsageCount: 5},
	}

	var err error
	withReadOnlyStdout(t, func() {
		err = printPackageList(packages, formatCSV, nil)
	})
	if err == nil {
		t.Fatal("Expected CSV writer error")
	}
}

func TestManagePackagesDryRun(t *testing.T) {
	removalFixture(t)
	cmd := manageCommandForTest(t, "--uninstall", "jq", "--dry-run")
	out := captureStdout(t, func() {
		if err := managePackages(cmd, nil); err != nil {
			t.Fatalf("managePackages failed: %v", err)
		}
	})
	if !strings.Contains(out, "HOMEBREW_NO_AUTOREMOVE=1 brew uninstall jq") {
		t.Fatalf("expected dry-run plan, got: %q", out)
	}
}

func TestManagePackagesSearch(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name: "ripgrep",
		Tool: core.ToolHomebrew,
	})
	closeTestStore(t, store)

	cmd := manageCommandForTest(t, "--search", "rip")
	out := captureStdout(t, func() {
		if err := managePackages(cmd, nil); err != nil {
			t.Fatalf("managePackages failed: %v", err)
		}
	})
	if !strings.Contains(out, "ripgrep") {
		t.Fatalf("expected ripgrep in output, got: %q", out)
	}
}

func TestPackageBrowserQuitsCleanly(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew})
	closeTestStore(t, store)

	var runErr error
	var output string
	withStdin(t, "q", func() {
		output = captureStderr(t, func() {
			canUninstall := false
			runErr = runPackageBrowser(canUninstall, "")
		})
	})
	if runErr != nil {
		t.Fatalf("runPackageBrowser failed: %v", runErr)
	}
	hasTitle := strings.Contains(output, "DIU Packages")
	hasQuitAction := strings.Contains(output, "q quit")
	hasBrowserOutput := hasTitle && hasQuitAction
	if !hasBrowserOutput {
		t.Fatalf("browser output = %q", output)
	}
	assertOutputOmits(t, output, "Action:")
}

func TestPackageBrowserSelectionFollowsArrowAndPageKeys(t *testing.T) {
	packages := make([]*core.PackageInfo, 15)
	browser := packageBrowser{terminal: &browserTerminal{rows: 17, columns: 80}}
	cases := []struct {
		key               string
		selection, offset int
	}{{"up", 0, 0}, {"down", 1, 0}, {"pagedown", 13, 12},
		{"pagedown", 14, 12}, {"down", 14, 12}, {"pageup", 2, 0}, {"up", 1, 0}}
	for _, tt := range cases {
		if _, err := browser.handleInput(tt.key, packages); err != nil {
			t.Fatal(err)
		}
		offset := browser.pageOffset()
		isWrong := browser.selection != tt.selection || offset != tt.offset
		if isWrong {
			t.Fatalf("%s: selection/offset = %d/%d, want %d/%d", tt.key,
				browser.selection, offset, tt.selection, tt.offset)
		}
	}
}

func TestPackageBrowserEmptySelectionIsHarmless(t *testing.T) {
	browser := packageBrowser{canUninstall: true}
	for _, key := range []string{"up", "down", "pageup", "pagedown", "enter", "u", "?"} {
		if _, err := browser.handleInput(key, nil); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
}

func TestPackageBrowserKeepsSelectionOnResize(t *testing.T) {
	terminal := &browserTerminal{rows: 36, columns: 120}
	browser := packageBrowser{terminal: terminal}
	browser.navigate("pagedown", 60)
	if browser.selection != 31 {
		t.Fatalf("page down selected %d, want 31", browser.selection)
	}
	terminal.rows = 18
	if browser.pageOffset() != 26 {
		t.Fatalf("resized page starts at %d, want 26", browser.pageOffset())
	}
	browser.search = "pkg"
	browser.notice = "uninstall cancelled"
	browser.navigate("pageup", 60)
	if browser.selection != 20 {
		t.Fatalf("page up with filter and notice selected %d, want 20", browser.selection)
	}
}

func TestPackageBrowserEnterShowsHighlightedDetails(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "one", Tool: core.ToolNPM})
	updateTestPackage(t, store, &core.PackageInfo{Name: "two", Tool: core.ToolNPM, Version: "2.0"})
	closeTestStore(t, store)
	canUninstall := false
	output := runPackageBrowserForTest(t, "\x1b[B\rq", canUninstall)
	assertOutputContains(t, output, "Version: 2.0")
	assertOutputContains(t, output, "↑/↓")
	assertOutputOmits(t, output, "Action:")
}

func TestPackageBrowserFitsDetailsAboveFooter(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	pkg.Version, pkg.Path = "1", "/opt/diu/jq"
	pkg.Description = strings.Repeat("description ", 15)
	terminal := &browserTerminal{rows: 12, columns: 40}
	browser := packageBrowser{detail: pkg, terminal: terminal}
	output := captureStderr(t, func() { browser.printScreen(nil) })
	detail, _, _ := strings.Cut(output, "\x1b[11;1H")
	assertOutputContains(t, detail, "Path: /opt/diu/jq")
	if strings.Count(detail, "\n") > 10 {
		t.Fatalf("detail overlaps the footer: %q", detail)
	}
	for _, line := range strings.Split(detail, "\n") {
		if dx.VisibleWidth(line) > terminal.columns {
			t.Fatalf("detail wraps: %q", line)
		}
	}
}

func TestPackageBrowserShowsResizeHintForShortDetails(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	terminal := &browserTerminal{rows: 8, columns: 80}
	browser := packageBrowser{detail: pkg, terminal: terminal}
	output := captureStderr(t, func() { browser.printScreen(nil) })
	assertOutputContains(t, output, "Resize terminal to see package details")
	assertOutputContains(t, output, "Esc back")
}

func TestPackageBrowserWrapsDescriptionInDetails(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	pkg.Description = "Loads TypeScript scripts at runtime.\nWorks with local configuration."
	terminal := &browserTerminal{rows: 24, columns: 40}
	browser := packageBrowser{detail: pkg, terminal: terminal}
	output := captureStderr(t, func() { browser.printScreen(nil) })
	assertOutputContains(t, output, "Description: Loads TypeScript scripts at\n")
	assertOutputContains(t, output, "             runtime.\n")
	assertOutputContains(t, output, "             Works with local\n")
	assertOutputContains(t, output, "             configuration.\n")
}

func TestBrowserShowsPackageFirstMetadata(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	browser := packageBrowser{canUninstall: true}
	output := captureStderr(t, func() { browser.printScreen([]*core.PackageInfo{pkg}) })
	previous := -1
	for _, header := range []string{"package", "scope", "recorded", "last seen", "required by", "description"} {
		index := strings.Index(output, header)
		if index <= previous {
			t.Fatalf("column %q out of order: %q", header, output)
		}
		previous = index
	}
	badMainRow := !strings.Contains(output, "115094") || strings.Contains(output, "homebrew")
	if badMainRow {
		t.Fatalf("main row hides count or shows manager: %q", output)
	}
}

func TestBrowserProjectLinkOnlyWrapsMarker(t *testing.T) {
	t.Setenv("DIU_COLOR", "always")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	pkg := browserDisplayPackage()
	browser := packageBrowser{canUninstall: true}
	output := captureStderr(t, func() { browser.printScreen([]*core.PackageInfo{pkg}) })
	opening := "\x1b]8;;https://jqlang.org/\x1b\\"
	linkIndex := strings.Index(output, opening)
	descriptionIndex := strings.Index(output, "JSON processor")
	missingContent := linkIndex < 0 || descriptionIndex < 0
	linkWrapsDescription := linkIndex < descriptionIndex
	invalidLink := missingContent || linkWrapsDescription
	if invalidLink {
		t.Fatalf("description is missing or inside the link: %q", output)
	}
	if !strings.Contains(output, opening+"\x1b[38;2;255;105;180m↗ \x1b[0m") {
		t.Fatalf("project link should include the space after the arrow: %q", output)
	}
}

func TestPackageRowsColorUsageByCount(t *testing.T) {
	t.Setenv("DIU_COLOR", "always")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	for count, colored := range packageUsageColorCases() {
		pkg := &core.PackageInfo{Name: "tool", UsageCount: count}
		rows := packageRows([]*core.PackageInfo{pkg}, 0, nil, io.Discard)
		if !strings.Contains(rows[0], colored) {
			t.Fatalf("usage %d has the wrong color: %q", count, rows[0])
		}
	}
}

func packageUsageColorCases() map[int]string {
	return map[int]string{
		0:      "\x1b[2m       0\x1b[0m",
		1:      "\x1b[33m       1\x1b[0m",
		99:     "\x1b[33m      99\x1b[0m",
		100:    "\x1b[32m     100\x1b[0m",
		115094: "\x1b[32m  115094\x1b[0m",
	}
}

func browserDisplayPackage() *core.PackageInfo {
	return &core.PackageInfo{
		Name: "jq", Tool: core.ToolHomebrew, UsageCount: 115094,
		Description: "JSON processor", Homepage: "https://jqlang.org/",
		LastUsed: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
	}
}

func TestBrowserFitsLongDescriptionsWithinEightyColumns(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	pkg.Name = strings.Repeat("long", 10)
	pkg.Description = strings.Repeat("description ", 30)
	browser := packageBrowser{canUninstall: true}
	output := captureStderr(t, func() { browser.printScreen([]*core.PackageInfo{pkg}) })
	if !strings.Contains(output, "description ") {
		t.Fatalf("description omitted: %q", output)
	}
	if !strings.Contains(output, "↗") {
		t.Fatalf("project marker was lost during truncation: %q", output)
	}
	for _, line := range strings.Split(output, "\n") {
		if dx.VisibleWidth(line) > 80 {
			t.Fatalf("browser line exceeds 80 columns: %q", line)
		}
	}
}

func TestBrowserDescriptionUsesAvailableColumns(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	pkg.Description = strings.Repeat("界", 34)
	terminal := &browserTerminal{rows: 24, columns: 140}
	browser := packageBrowser{terminal: terminal}
	packages := []*core.PackageInfo{pkg}
	for _, columns := range []int{140, 80, 32} {
		terminal.columns = columns
		output := captureStderr(t, func() { browser.printList(cliOutput(), packages, columns) })
		row := assertBrowserTableMargins(t, output, columns)
		showFullDescription := columns == 140
		if strings.Contains(row, pkg.Description+" ↗") != showFullDescription {
			t.Fatalf("description in %d columns: %q", columns, row)
		}
	}
}

func TestBrowserReservesDescriptionWidthOnWideTerminals(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := browserDisplayPackage()
	pkg.Name = strings.Repeat("long-package-", 4)
	pkg.Description = "Runtime TypeScript loader with ESM support and module resolution"
	key := pkg.Tool + "/" + pkg.Name
	users := []string{"one-long-dependent-package", "another-long-dependent-package"}
	dependents := map[string][]string{key: users}
	terminal := &browserTerminal{rows: 24, columns: 120}
	browser := packageBrowser{terminal: terminal, dependents: dependents}
	packages := []*core.PackageInfo{pkg}
	output := captureStderr(t, func() { browser.printList(cliOutput(), packages, terminal.columns) })
	row := assertBrowserTableMargins(t, output, terminal.columns)
	assertOutputContains(t, row, "Runtime TypeScript loader with ESM")
}

func assertBrowserTableMargins(t *testing.T, output string, columns int) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	header, row := lines[len(lines)-2], lines[len(lines)-1]
	headerFits := strings.HasPrefix(header, "      package") && dx.VisibleWidth(header) < columns
	rowFits := strings.HasPrefix(row, " >") && dx.VisibleWidth(row) == columns-1
	hasMargins := headerFits && rowFits
	if !hasMargins {
		t.Fatalf("expected one column on each side in a %d-column terminal: %q", columns, output)
	}
	return row
}

func TestManagePackagesShowsDependentsOutsideSearch(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "runtime", Tool: core.ToolHomebrew})
	updateTestPackage(t, store, &core.PackageInfo{Name: "consumer", Tool: core.ToolHomebrew, Dependencies: []string{"runtime"}})
	closeTestStore(t, store)
	cmd := manageCommandForTest(t, "--search", "runtime")
	output := captureStdout(t, func() {
		if err := managePackages(cmd, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(output, "consumer") {
		t.Fatalf("dependent outside search disappeared: %q", output)
	}
}

func TestPackageDirectoryFlagsFocusRecordedUses(t *testing.T) {
	config := setupTestHomeConfig(t)
	directory := t.TempDir()
	t.Chdir(directory)
	current, err := packageDirectoryForTest()
	if err != nil {
		t.Fatal(err)
	}
	addDirectoryUsageFixture(t, config, current)
	for _, args := range [][]string{{"--cwd"}, {"-c"}, {"manage", "--cwd"}} {
		output := captureStdout(t, func() {
			if err := newRootCommand().Execute(args); err != nil {
				t.Fatal(err)
			}
		})
		assertOutputContains(t, output, "in-project")
		assertOutputOmits(t, output, "outside-project")
	}
}

func packageDirectoryForTest() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(directory)
}

func addDirectoryUsageFixture(t *testing.T, config *core.Config, directory string) {
	t.Helper()
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	child := filepath.Join(directory, "scripts")
	for name, location := range map[string]string{"in-project": child, "outside-project": directory + "-other"} {
		record := &core.ExecutionRecord{
			Kind: core.ExecutionKindLaunchAttempt, Tool: core.ToolExecutable, Command: name,
			WorkingDir: location, PackagesAffected: []string{name},
		}
		if err := store.AddExecution(record); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageBrowserNavigatesSearchesAndShowsDetails(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	addBrowserNavigationPackages(t)

	input := "np/target\n\x1bq"
	canUninstall := false
	output := runPackageBrowserForTest(t, input, canUninstall)
	for _, text := range []string{"Search: target", "target-package", "Version: 1.2.3", "Path: /opt/target"} {
		if !strings.Contains(output, text) {
			t.Fatalf("browser output = %q, want %q", output, text)
		}
	}
}

func TestPackageDetailsIdentifyGlobalNodeInstall(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	out := cliOutput()
	global := &core.PackageInfo{
		Name: "jiti", Tool: core.ToolBun, Version: "2.6.1",
		Path: "/home/user/.bun/install/global/node_modules/jiti",
	}
	globalLines := packageDetailLines(out, global, nil)
	assertOutputContains(t, strings.Join(globalLines, "\n"), "Install scope: Global")
	local := &core.PackageInfo{
		Name: "jiti", Tool: core.ToolExecutable,
		Path: "/work/project/node_modules/jiti/lib/jiti-cli.mjs",
	}
	localLines := packageDetailLines(out, local, nil)
	assertOutputOmits(t, strings.Join(localLines, "\n"), "Install scope: Global")
}

func TestPackageRowsDistinguishGlobalAndUnknownScope(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	packages := []*core.PackageInfo{
		{Name: "jiti", Tool: core.ToolBun, Version: "2.6.1", Path: "/bun/global/node_modules/jiti"},
		{Name: "jiti", Tool: core.ToolExecutable, Path: "/project/node_modules/.bin/jiti"},
	}
	rows := packageRows(packages, 0, nil, io.Discard)
	assertOutputContains(t, rows[0], "Global")
	assertOutputContains(t, rows[1], "jiti project")
	assertOutputOmits(t, rows[1], "Global")
	values := packageRowValues(packages[1], 2, nil)
	if values[packageDescriptionColumn] != "—" {
		t.Fatalf("executable description = %q, want —", values[packageDescriptionColumn])
	}
}

func TestPackageTablesDistinguishExecutableCopies(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	packages := []*core.PackageInfo{
		{Name: "/usr/local/bin/go", Tool: core.ToolExecutable, Path: "/usr/local/bin/go"},
		{Name: "/opt/homebrew/bin/go", Tool: core.ToolExecutable, Path: "/opt/homebrew/bin/go"},
	}
	browser := packageBrowser{}
	interactive := captureStderr(t, func() { browser.printScreen(packages) })
	plain := strings.Join(packageRows(packages, 0, nil, io.Discard), "\n")
	for _, output := range []string{interactive, plain} {
		assertOutputContains(t, output, "go /usr/local")
		assertOutputContains(t, output, "go /opt/homebrew")
	}
}

func TestPackageBrowserUninstallsConfirmedPackage(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	config, _ := nodeRemovalFixture(t, "curl")
	canUninstall := true
	output := runPackageBrowserForTest(t, "/curl\x1b[Buyq", canUninstall)
	assertOutputContains(t, output, "Uninstall global curl (npm)?")
	assertOutputContains(t, output, "Couldn’t check what needs curl.")
	assertOutputContains(t, output, "[y/N]")
	if !strings.Contains(output, "[ok] curl uninstalled") {
		t.Fatalf("browser output = %q", output)
	}
	assertFileContents(t, os.Getenv("REMOVALS"), "uninstall -g curl\n")
	assertNoNPMPackagesTracked(t, config)
	assertOutputOmits(t, output, "Package number")
}

func TestPackageBrowserRemovesBunLauncher(t *testing.T) {
	_, launcher, script := bunLauncherFixture(t)
	output := runPackageBrowserForTest(t, "unq", allowRemoval)
	assertOutputContains(t, output, "Remove logsdx from PATH?")
	assertOutputContains(t, output, "[y/N]")
	assertOutputContains(t, output, "uninstall cancelled")
	assertFileContents(t, launcher, "fixture\n")

	output = runPackageBrowserForTest(t, "uyq", allowRemoval)
	assertOutputContains(t, output, "logsdx removed from PATH")
	assertFileMissing(t, launcher)
	assertFileContents(t, script, "fixture\n")
	registration := filepath.Join(os.Getenv("BUN_INSTALL_GLOBAL_DIR"), "node_modules", "logsdx", "cli.js")
	assertFileContents(t, registration, "fixture\n")
}

func TestPackageBrowserRefusesReplacedBunLauncher(t *testing.T) {
	pkg, launcher, script := bunLauncherFixture(t)
	browser := packageBrowser{canUninstall: true}
	err := browser.openUninstall(pkg)
	isOpen := err == nil && browser.pendingUninstall != nil
	if !isOpen {
		t.Fatalf("opening dialog: %v, %s", err, browser.notice)
	}
	if err := os.Rename(launcher, launcher+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script, launcher); err != nil {
		t.Fatal(err)
	}
	acceptRemoval(t, &browser)
	assertOutputContains(t, browser.notice, "installation changed")
	assertFileContents(t, launcher, "fixture\n")
}

func TestPackageBrowserKeepsUnselectedBunLauncher(t *testing.T) {
	config, launcher, _ := setupBunLauncherFixture(t)
	watched := executableFixtureDir(t, "logsdx")
	bin := filepath.Dir(launcher)
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolBun: {watched}}
	t.Setenv("PATH", strings.Join([]string{watched, bin}, string(os.PathListSeparator)))
	scanBunLauncherInventory(t, config)

	_ = runPackageBrowserForTest(t, "uyq", allowRemoval)
	assertFileContents(t, launcher, "fixture\n")
	t.Setenv("PATH", bin)
	_ = runPackageBrowserForTest(t, "uyq", allowRemoval)
	assertFileContents(t, launcher, "fixture\n")
	assertFileContents(t, filepath.Join(watched, "logsdx"), "#!/bin/sh\nexit 0\n")
}

func bunLauncherFixture(t *testing.T) (*core.PackageInfo, string, string) {
	t.Helper()
	config, launcher, script := setupBunLauncherFixture(t)
	scanBunLauncherInventory(t, config)
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	pkg, err := store.GetPackage(core.ToolBun, "logsdx")
	if err != nil {
		t.Fatal(err)
	}
	return pkg, launcher, script
}

func scanBunLauncherInventory(t *testing.T, config *core.Config) {
	t.Helper()
	config.Monitoring.EnabledTools = []string{core.ToolBun}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	_ = captureStderr(t, func() {
		activity := cliOutput().StartActivity("Scanning")
		defer activity.Stop()
		if _, err := scanInventory(config, activity); err != nil {
			t.Fatal(err)
		}
	})
}

func setupBunLauncherFixture(t *testing.T) (*core.Config, string, string) {
	t.Helper()
	config := setupTestHomeConfig(t)
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, core.OwnerDirectoryMode); err != nil {
		t.Fatal(err)
	}
	globalDir := t.TempDir()
	t.Setenv("BUN_INSTALL", root)
	t.Setenv("BUN_INSTALL_BIN", bin)
	t.Setenv("BUN_INSTALL_GLOBAL_DIR", globalDir)
	t.Setenv("PATH", bin)
	script := filepath.Join(t.TempDir(), "cli.js")
	writeExecutableForTest(t, script, "fixture\n")
	launcher := filepath.Join(bin, "logsdx")
	linkBunLauncher(t, launcher, globalDir, script)
	return config, launcher, script
}

func linkBunLauncher(t *testing.T, launcher, globalDir, script string) {
	t.Helper()
	modules := filepath.Join(globalDir, "node_modules")
	if err := os.Mkdir(modules, core.OwnerDirectoryMode); err != nil {
		t.Fatal(err)
	}
	registration := filepath.Join(modules, "logsdx")
	if err := os.Symlink(filepath.Dir(script), registration); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(registration, filepath.Base(script))
	relative, err := filepath.Rel(filepath.Dir(launcher), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(relative, launcher); err != nil {
		t.Fatal(err)
	}
}

func assertNoNPMPackagesTracked(t *testing.T, config *core.Config) {
	t.Helper()

	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	packages, err := store.GetPackages(core.ToolNPM)
	if err != nil {
		t.Fatalf("GetPackages failed: %v", err)
	}
	if len(packages) != 0 {
		t.Fatalf("packages after uninstall = %#v", packages)
	}
}

func TestPackageBrowserCancelsUninstall(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	config, _ := nodeRemovalFixture(t, "typescript")
	canUninstall := true
	output := runPackageBrowserForTest(t, "\nu\nq", canUninstall)
	assertOutputContains(t, output, "[y/N]")
	assertOutputContains(t, output, "uninstall cancelled")
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	packages, err := store.GetPackages(core.ToolNPM)
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) != 1 {
		t.Fatalf("cancelled uninstall changed inventory: %v", packages)
	}
}

func TestPackageBrowserSearchCancelsWithoutChangingSelection(t *testing.T) {
	browser := packageBrowser{search: "old", selection: 13, terminal: &browserTerminal{rows: 18, columns: 80}}
	for _, key := range []string{"/", "q", "u", "escape"} {
		if _, err := browser.handleInput(key, nil); err != nil {
			t.Fatal(err)
		}
	}
	isWrongPosition := browser.selection != 13 || browser.pageOffset() != 12
	isWrong := browser.search != "old" || isWrongPosition
	if isWrong {
		t.Fatalf("cancelled search changed browser: %+v", browser)
	}
}

func TestPackageBrowserSearchAppliesTextAndBackspace(t *testing.T) {
	addBrowserNavigationPackages(t)
	canUninstall := false
	output := runPackageBrowserForTest(t, "/targeté\x7f", canUninstall)
	screens := strings.Split(output, "DIU Packages")
	noMatch, match := screens[len(screens)-2], screens[len(screens)-1]
	assertOutputContains(t, noMatch, "No packages found")
	assertOutputContains(t, match, "target-package")
	assertOutputOmits(t, match, "package-00")
}

func TestPackageBrowserReadOnlyDoesNotAskToUninstall(t *testing.T) {
	addBrowserNavigationPackages(t)
	canUninstall := false
	output := runPackageBrowserForTest(t, "uq", canUninstall)
	assertOutputOmits(t, output, "[y/N]")
	assertOutputOmits(t, output, "u uninstall")
}

func TestPackageBrowserEOFExitsCleanly(t *testing.T) {
	setupTestHomeConfig(t)
	canUninstall := true
	output := runPackageBrowserForTest(t, "", canUninstall)
	assertOutputContains(t, output, "No packages found")
}

func TestPackageBrowserConfirmationEOFExits(t *testing.T) {
	nodeRemovalFixture(t, "typescript")
	canUninstall := true
	output := runPackageBrowserForTest(t, "u", canUninstall)
	assertOutputContains(t, output, "[y/N]")
	assertOutputOmits(t, output, "uninstalled")
}

func TestPackageBrowserEmptySearchClearsFilter(t *testing.T) {
	browser := packageBrowser{search: "old"}
	for _, key := range []string{"/", "enter"} {
		if _, err := browser.handleInput(key, nil); err != nil {
			t.Fatal(err)
		}
	}
	if browser.search != "" {
		t.Fatalf("empty search retained filter: %q", browser.search)
	}
}

func addBrowserNavigationPackages(t *testing.T) {
	t.Helper()

	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	for index := 0; index < 24; index++ {
		name := fmt.Sprintf("package-%02d", index)
		updateTestPackage(t, store, &core.PackageInfo{Name: name, Tool: core.ToolNPM})
	}
	updateTestPackage(t, store, browserTargetPackage())
	closeTestStore(t, store)
}

func browserTargetPackage() *core.PackageInfo {
	return &core.PackageInfo{
		Name:       "target-package",
		Tool:       core.ToolNPM,
		Version:    "1.2.3",
		Path:       "/opt/target",
		UsageCount: 4,
	}
}

func runPackageBrowserForTest(t *testing.T, input string, canUninstall bool) string {
	t.Helper()

	var runErr error
	var output string
	withStdin(t, input, func() {
		output = captureStderr(t, func() {
			runErr = runPackageBrowser(canUninstall, "")
		})
	})
	if runErr != nil {
		t.Fatalf("runPackageBrowser failed: %v", runErr)
	}
	return output
}

func TestUninstallByNameNotFound(t *testing.T) {
	setupTestHomeConfig(t)
	shouldAssumeYes := true
	shouldDryRun := false
	err := uninstallByName("nonexistent", "", shouldAssumeYes, shouldDryRun)
	if err == nil {
		t.Fatal("expected not-found error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected 'not found', got %v", err)
	}
}

func TestUninstallByNameRequiresYes(t *testing.T) {
	setupTestHomeConfig(t)
	shouldAssumeYes := false
	shouldDryRun := false
	err := uninstallByName("anything", "", shouldAssumeYes, shouldDryRun)
	if err == nil {
		t.Fatal("expected --yes required error")
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes message, got %v", err)
	}
}

func TestUninstallByNameMultipleMatches(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "lodash", Tool: core.ToolHomebrew})
	updateTestPackage(t, store, &core.PackageInfo{Name: "lodash", Tool: core.ToolNPM})
	closeTestStore(t, store)

	shouldAssumeYes := true
	shouldDryRun := false
	err := uninstallByName("lodash", "", shouldAssumeYes, shouldDryRun)
	if err == nil {
		t.Fatal("expected multiple-matches error")
	}
	if !strings.Contains(err.Error(), "multiple packages") {
		t.Fatalf("expected multiple-packages error, got %v", err)
	}
}

func TestUninstallByNameDryRun(t *testing.T) {
	marker := removalFixture(t)
	out := captureStdout(t, func() {
		if err := uninstallByName("jq", "", !assumeRemoval, previewRemoval); err != nil {
			t.Fatal(err)
		}
	})
	if out != "HOMEBREW_NO_AUTOREMOVE=1 brew uninstall jq\n" {
		t.Fatalf("preview = %q", out)
	}
	assertFileMissing(t, marker)
}

func TestUninstallByNameDryRunPipUsesResolvedCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	prependFakeCommand(t, "pip3", `#!/bin/sh
case "$1" in
 list) echo '[{"name":"ruff","version":"1"}]';;
 inspect) echo '{"version":"1","installed":[{"metadata_location":"/env/ruff","metadata":{"name":"ruff","version":"1"}}]}';;
 show) printf 'Name: ruff\nVersion: 1\nRequires:\n';;
 *) exit 2;;
esac
`)
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "ruff", Tool: core.ToolPip, Version: "1", Path: "/env/ruff"})
	closeTestStore(t, store)

	out := captureStdout(t, func() {
		shouldAssumeYes := false
		shouldDryRun := true
		if err := uninstallByName("ruff", "", shouldAssumeYes, shouldDryRun); err != nil {
			t.Fatalf("dry-run uninstall failed: %v", err)
		}
	})
	if !strings.Contains(out, "pip3 uninstall -y ruff") {
		t.Fatalf("expected pip3 uninstall plan, got: %q", out)
	}
}

func TestUninstallByNameAssumeYesExecutes(t *testing.T) {
	removalFixture(t)
	out := captureStderr(t, func() {
		shouldAssumeYes := true
		shouldDryRun := false
		if err := uninstallByName("jq", "", shouldAssumeYes, shouldDryRun); err != nil {
			t.Fatalf("uninstall failed: %v", err)
		}
	})
	if !strings.Contains(out, "uninstalled") {
		t.Fatalf("expected uninstalled, got: %q", out)
	}
}

func seedJSONPackages(t *testing.T, config *core.Config) {
	t.Helper()
	store := openTestStore(t, config)
	old := time.Now().Add(-60 * 24 * time.Hour)
	updateTestPackage(t, store, &core.PackageInfo{Name: "old", Tool: core.ToolNPM, LastUsed: old, UsageCount: 10})
	updateTestPackage(t, store, &core.PackageInfo{Name: "recent", Tool: core.ToolNPM, LastUsed: time.Now(), UsageCount: 2})
	updateTestPackage(t, store, &core.PackageInfo{Name: "jq", Tool: core.ToolHomebrew, LastUsed: old, UsageCount: 20})
	closeTestStore(t, store)
}

func TestPackagesJSONFilters(t *testing.T) {
	config := setupTestHomeConfig(t)
	seedJSONPackages(t, config)
	output := jsonCommandOutput(t, "packages", "-f", "json", "--tool", "npm", "--unused", "30d")
	var packages []core.PackageInfo
	if err := json.Unmarshal([]byte(output), &packages); err != nil {
		t.Fatal(err)
	}
	if len(packages) != 1 {
		t.Fatalf("packages = %#v", packages)
	}
	if packages[0].Name != "old" {
		t.Fatalf("package = %#v", packages[0])
	}
}

func TestPackagesJSONNoFilterMatches(t *testing.T) {
	config := setupTestHomeConfig(t)
	seedJSONPackages(t, config)
	output := jsonCommandOutput(t, "packages", "--format", "json", "--unused", "365d")
	if strings.TrimSpace(output) != "[]" {
		t.Fatalf("output = %q, want []", output)
	}
}

func TestFilterPackagesSearchAndUnused(t *testing.T) {
	packages := filterPackageFixtures()
	assertPackageFilter(t, packages, packageListOptions{Search: "jq"}, "jq")
	assertPackageFilter(t, packages, packageListOptions{Unused: "24h"}, "ripgrep")
}

func filterPackageFixtures() []*core.PackageInfo {
	return []*core.PackageInfo{
		{Name: "jq", Tool: core.ToolHomebrew, UsageCount: 3, LastUsed: time.Now()},
		{Name: "ripgrep", Tool: core.ToolHomebrew, UsageCount: 0},
	}
}

func assertPackageFilter(
	t *testing.T,
	packages []*core.PackageInfo,
	options packageListOptions,
	wantName string,
) {
	t.Helper()

	filtered, err := filterPackages(packages, options)
	if err != nil {
		t.Fatalf("filterPackages failed: %v", err)
	}
	hasExpectedPackage := len(filtered) == 1 && filtered[0].Name == wantName
	if !hasExpectedPackage {
		t.Fatalf("Expected only %s, got %v", wantName, filtered)
	}
}

func TestPrintPackageListNumbersFromOne(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "jq", Tool: core.ToolHomebrew},
		{Name: "eslint", Tool: core.ToolNPM},
	}

	var printErr error
	output := captureStdout(t, func() {
		printErr = printPackageList(packages, formatTable, nil)
	})
	if printErr != nil {
		t.Fatalf("printPackageList failed: %v", printErr)
	}

	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	hasLines := len(lines) > 1
	hasFirstNumber := hasLines && strings.HasPrefix(lines[1], "1 ")
	if !hasFirstNumber {
		t.Fatalf("first package row = %q, want numbering from 1", output)
	}
}

func TestUninstallPlan(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	prependFakeCommand(t, pip3CommandName, "#!/bin/sh\nexit 0\n")

	for _, tt := range uninstallPlanCases {
		t.Run(tt.name, func(t *testing.T) {
			assertUninstallPlan(t, tt)
		})
	}
}

func TestUninstallPlanRejectsUnownedExecutable(t *testing.T) {
	pkg := &core.PackageInfo{Name: "pnpm", Tool: core.ToolExecutable}
	if supportsUninstall(pkg) {
		t.Fatal("unmapped executable permits automatic uninstall")
	}
	if command, err := uninstallPlan(pkg); err == nil {
		t.Fatalf("unmapped executable produced an uninstall command: %v", command)
	}
}

func TestUninstallPlanPipxUsesScannedIdentity(t *testing.T) {
	_, root := pipxExecutableFixture(t)
	pkg := pipxPackageFixture(root)
	plan, err := uninstallPlan(pkg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pipx", "uninstall", "px-tools@dev"}
	isExpected := slices.Equal(plan, want) && supportsUninstall(pkg)
	if !isExpected {
		t.Fatalf("plan = %v, want %v", plan, want)
	}
}

func TestUninstallPlanKrewVerifiesInstalledLocation(t *testing.T) {
	_, root := krewExecutableFixture(t)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	pkg := &core.PackageInfo{Name: "ctx", Tool: core.ToolKrew, Version: "v1.2.3", Path: filepath.Join(root, "store", "ctx", "v1.2.3")}
	plan, err := uninstallPlan(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan, " "); got != "kubectl-krew uninstall ctx" {
		t.Fatalf("uninstall plan = %q", got)
	}
	assertKrewUnsafeRemoval(t, pkg)
}

func assertKrewUnsafeRemoval(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()
	for _, name := range []string{"krew", "../ctx", "--all", "unknown"} {
		pkg.Name = name
		if _, err := uninstallPlan(pkg); err == nil {
			t.Errorf("unsafe Krew removal accepted for %q", name)
		}
	}
}

func TestUninstallPlanKrewRejectsChangedLocation(t *testing.T) {
	_, root := krewExecutableFixture(t)
	pkg := &core.PackageInfo{Name: "ctx", Tool: core.ToolKrew, Version: "v0.0.1", Path: filepath.Join(root, "store", "ctx", "v0.0.1")}
	if _, err := uninstallPlan(pkg); err == nil {
		t.Fatal("accepted a Krew installation changed since the scan")
	}
}

func TestUninstallPlanRubyGemsUsesSelectedVersionAndLocation(t *testing.T) {
	_, root := gemExecutableFixture(t)
	pkg := &core.PackageInfo{Name: "cli-tools", Version: "2.0.0", Tool: core.ToolGem, Path: filepath.Join(root, "gems", "cli-tools-2.0.0")}
	plan, err := uninstallPlan(pkg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"gem", "uninstall", "cli-tools", "--version", "2.0.0", "--install-dir", root, "--platform", "ruby", "--executables", "--abort-on-dependent", "--no-user-install", "--no-force", "--no-ignore-dependencies"}
	if !slices.Equal(plan, want) {
		t.Fatalf("plan = %v, want %v", plan, want)
	}
}

func TestUninstallPlanRubyGemsRejectsChangedOrProtectedInstall(t *testing.T) {
	_, root := gemExecutableFixture(t)
	for _, changed := range []string{"version", "location", "default"} {
		t.Run(changed, func(t *testing.T) {
			pkg := &core.PackageInfo{Name: "cli-tools", Version: "2.0.0", Tool: core.ToolGem, Path: filepath.Join(root, "gems", "cli-tools-2.0.0")}
			switch changed {
			case "version":
				pkg.Version = "1.0.0"
			case "location":
				pkg.Path = filepath.Join(t.TempDir(), "gems", "cli-tools-2.0.0")
			case "default":
				t.Setenv("DIU_GEM_JSON", strings.ReplaceAll(os.Getenv("DIU_GEM_JSON"), `"default":false`, `"default":true`))
			}
			if plan, err := uninstallPlan(pkg); err == nil {
				t.Fatalf("unsafe gem removal accepted: %v", plan)
			}
		})
	}
}

func TestUninstallPlanPipxUsesInjectedOnlyInstall(t *testing.T) {
	pkg := pipxInjectedUninstallFixture(t)
	plan, err := uninstallPlan(pkg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pipx", "uninstall", "px-tools@dev"}
	if !slices.Equal(plan, want) {
		t.Fatalf("plan = %v, want parent uninstall %v", plan, want)
	}
}

func pipxInjectedUninstallFixture(t *testing.T) *core.PackageInfo {
	t.Helper()
	_, root := pipxExecutableFixture(t)
	output := `{"pipx_spec_version":"0.1","venvs":{"px-tools@dev":{"metadata":{
		"main_package":{"package":"px-tools","package_version":"1.0.0","suffix":"@dev",
			"include_apps":true,"apps":[],"app_paths":[]},
		"injected_packages":{"plugin":{"package":"plugin","package_version":"2.0.0","suffix":"",
			"include_apps":true,"apps":["px-one"],"app_paths":[
				{"__type__":"Path","__Path__":"/pipx-home/venvs/px-tools@dev/bin/px-one"}
			]}}
	}}}}`
	t.Setenv("DIU_PIPX_JSON", strings.ReplaceAll(output, "/pipx-home", root))
	return pipxPackageFixture(root)
}

func pipxPackageFixture(root string) *core.PackageInfo {
	return &core.PackageInfo{
		Name: "px-tools@dev", Tool: core.ToolPipx, Version: "1.0.0",
		Path: filepath.Join(root, "venvs", "px-tools@dev", "bin", "px-one"),
	}
}

func TestUninstallPlanPipxRejectsChangedInstall(t *testing.T) {
	_, root := pipxExecutableFixture(t)
	for _, changed := range []string{"version", "location", "unknown"} {
		pkg := pipxPackageFixture(root)
		switch changed {
		case "version":
			pkg.Version = "2.0.0"
		case "location":
			pkg.Path = filepath.Join(t.TempDir(), "venvs", pkg.Name, "bin", "px-one")
		case "unknown":
			pkg.Path = ""
		}
		if plan, err := uninstallPlan(pkg); err == nil {
			t.Fatalf("changed %s produced uninstall plan: %v", changed, plan)
		}
	}
}

func TestRunUninstallPipxPreservesFailureCode(t *testing.T) {
	_, root := pipxExecutableFixture(t)
	prependFakeCommand(t, "pipx", "#!/bin/sh\nif [ \"$1\" = list ]; then printf '%s' \"$DIU_PIPX_JSON\"; else exit 7; fi\n")
	err := runUninstall(pipxPackageFixture(root))
	var commandErr *dx.CommandError
	hasFailureCode := errors.As(err, &commandErr) && commandErr.Code == 7
	if !hasFailureCode {
		t.Fatalf("pipx uninstall error = %v, want exit code 7", err)
	}
}

func TestUninstallPlanCargoUsesVerifiedRoot(t *testing.T) {
	_, root := cargoExecutableFixture(t)
	pkg := &core.PackageInfo{Name: "ripgrep", Version: "14.1.1", Tool: core.ToolCargo, Path: filepath.Join(root, "bin", "rg")}
	plan, err := uninstallPlan(pkg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cargo", "uninstall", "--root", root, "ripgrep@14.1.1"}
	validPlan := slices.Equal(plan, want) && supportsUninstall(pkg)
	if !validPlan {
		t.Fatalf("plan = %v, want %v", plan, want)
	}
}

func TestUninstallPlanCargoRejectsChangedInventory(t *testing.T) {
	_, root := cargoExecutableFixture(t)
	for _, name := range []string{"ripgrep", "unlisted"} {
		pkg := &core.PackageInfo{Name: name, Version: "99.0.0", Tool: core.ToolCargo, Path: filepath.Join(root, "bin", "rg")}
		if plan, err := uninstallPlan(pkg); err == nil {
			t.Fatalf("changed inventory produced uninstall plan: %v", plan)
		}
	}
}

func TestUninstallPlanCargoRejectsUnknownRoot(t *testing.T) {
	cargoExecutableFixture(t)
	pkg := &core.PackageInfo{Name: "ripgrep", Version: "14.1.1", Tool: core.ToolCargo}
	if plan, err := uninstallPlan(pkg); err == nil {
		t.Fatalf("unverified root produced uninstall plan: %v", plan)
	}
}

func TestPrintDryRunUninstallQuotesCargoRoot(t *testing.T) {
	_, root := cargoExecutableFixture(t)
	root = filepath.Join(root, "custom root")
	pkg := &core.PackageInfo{Name: "ripgrep", Version: "14.1.1", Tool: core.ToolCargo, Path: filepath.Join(root, "bin", "rg")}
	output := captureStdout(t, func() {
		if err := printDryRunUninstall(pkg); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(output, "--root '"+root+"'") {
		t.Fatalf("unquoted root in dry-run: %q", output)
	}
}

type uninstallPlanCase struct {
	name string
	pkg  *core.PackageInfo
	want []string
}

var uninstallPlanCases = []uninstallPlanCase{
	{
		name: "homebrew",
		pkg:  &core.PackageInfo{Name: "jq", Tool: core.ToolHomebrew},
		want: []string{homebrewCommandName, uninstallSubcommand, "jq"},
	},
	{
		name: "npm",
		pkg:  &core.PackageInfo{Name: "eslint", Tool: core.ToolNPM},
		want: []string{npmCommandName, uninstallSubcommand, npmGlobalFlag, "eslint"},
	},
	{
		name: "pnpm",
		pkg:  &core.PackageInfo{Name: "tsx", Tool: core.ToolPNPM},
		want: []string{pnpmCommandName, removeSubcommand, npmGlobalFlag, "tsx"},
	},
	{
		name: "bun",
		pkg:  &core.PackageInfo{Name: "prettier", Tool: core.ToolBun},
		want: []string{bunCommandName, removeSubcommand, npmGlobalFlag, "prettier"},
	},
	{
		name: "pip",
		pkg:  &core.PackageInfo{Name: "ruff", Tool: core.ToolPip},
		want: []string{pip3CommandName, uninstallSubcommand, pipYesFlag, "ruff"},
	},
	{
		name: "uv",
		pkg:  &core.PackageInfo{Name: "black", Tool: core.ToolUV},
		want: []string{uvCommandName, "tool", uninstallSubcommand, "black"},
	},
	{
		name: "go executable",
		pkg:  &core.PackageInfo{Name: "golangci-lint", Tool: core.ToolGo, Path: "/Users/test/go/bin/golangci-lint"},
		want: []string{removeFilePlan},
	},
}

func assertUninstallPlan(t *testing.T, test uninstallPlanCase) {
	t.Helper()

	got, err := uninstallPlan(test.pkg)
	if err != nil {
		t.Fatalf("uninstallPlan failed: %v", err)
	}
	if strings.Join(got, " ") != strings.Join(test.want, " ") {
		t.Errorf("uninstallPlan() = %v, want %v", got, test.want)
	}
}

func TestValidatePackageManagerName(t *testing.T) {
	for _, name := range validPackageManagerNames {
		t.Run(name, func(t *testing.T) {
			if err := validatePackageManagerName(name); err != nil {
				t.Fatalf("validatePackageManagerName(%q) failed: %v", name, err)
			}
		})
	}

	for _, name := range invalidPackageManagerNames {
		t.Run(name, func(t *testing.T) {
			if err := validatePackageManagerName(name); err == nil {
				t.Fatalf("validatePackageManagerName(%q) should fail", name)
			}
		})
	}
}

var validPackageManagerNames = []string{
	"ripgrep",
	"@scope/tool",
	"owner/tap/tool",
}

var invalidPackageManagerNames = []string{
	"--help",
	"../tool",
	"tool;rm",
}

func TestValidateRemovableExecutablePath(t *testing.T) {
	tempDir := t.TempDir()
	executablePath := writeRemovableExecutable(t, tempDir)

	validated, err := validateRemovableExecutablePath(executablePath)
	if err != nil {
		t.Fatalf("validateRemovableExecutablePath failed: %v", err)
	}
	if validated != executablePath {
		t.Errorf("validateRemovableExecutablePath() = %s, want %s", validated, executablePath)
	}
	assertNonExecutablePathRejected(t, tempDir)
}

func writeRemovableExecutable(t *testing.T, tempDir string) string {
	t.Helper()

	executablePath := filepath.Join(tempDir, "tool")
	if err := os.WriteFile(executablePath, []byte("#!/bin/bash\nexit 0\n"), core.PrivateFileMode); err != nil {
		t.Fatalf("Failed to write executable: %v", err)
	}
	if err := os.Chmod(executablePath, core.OwnerExecutableMode); err != nil {
		t.Fatalf("Failed to mark executable: %v", err)
	}
	return executablePath
}

func assertNonExecutablePathRejected(t *testing.T, tempDir string) {
	t.Helper()

	nonExecutablePath := filepath.Join(tempDir, "notes.txt")
	if err := os.WriteFile(nonExecutablePath, []byte("not executable\n"), core.PrivateFileMode); err != nil {
		t.Fatalf("Failed to write non-executable: %v", err)
	}
	if _, err := validateRemovableExecutablePath(nonExecutablePath); err == nil {
		t.Fatal("Expected non-executable path validation to fail")
	}
}

func TestPackageCommandsUseStorage(t *testing.T) {
	config := setupTestHomeConfig(t)
	addPackageCommandFixtures(t, config)
	assertListPackagesUsesStorage(t)
	assertCheckPackagesUsesStorage(t)
	assertManagePackagesDryRun(t)
}

func addPackageCommandFixtures(t *testing.T, config *core.Config) {
	t.Helper()

	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name:       "jq",
		Tool:       core.ToolHomebrew,
		Version:    "1.7",
		UsageCount: 4,
		LastUsed:   time.Now().Add(-48 * time.Hour),
		Path:       filepath.Join(brewRootFixture(t), "jq"),
	})
	updateTestPackage(t, store, &core.PackageInfo{
		Name:       "eslint",
		Tool:       core.ToolNPM,
		Version:    "9.0.0",
		UsageCount: 2,
	})
	closeTestStore(t, store)
}

func assertListPackagesUsesStorage(t *testing.T) {
	t.Helper()

	listOutput := captureStdout(t, func() {
		if err := listPackages(packagesCommandForTest(t, "--tool", "homebrew"), nil); err != nil {
			t.Fatalf("listPackages failed: %v", err)
		}
	})
	hasListTitle := strings.Contains(listOutput, "Tracked Packages")
	hasListPackage := strings.Contains(listOutput, "jq (1.7)")
	hasListOutput := hasListTitle && hasListPackage
	if !hasListOutput {
		t.Fatalf("Unexpected list output:\n%s", listOutput)
	}
}

func assertCheckPackagesUsesStorage(t *testing.T) {
	t.Helper()

	checkOutput := captureStdout(t, func() {
		if err := checkPackages(checkCommandForTest(t, "--search", "eslint", "--format", "json"), nil); err != nil {
			t.Fatalf("checkPackages failed: %v", err)
		}
	})
	var packages []core.PackageInfo
	if err := json.Unmarshal([]byte(checkOutput), &packages); err != nil {
		t.Fatalf("Failed to decode package JSON %q: %v", checkOutput, err)
	}
	hasPackageCount := len(packages) == 1
	hasPackageName := hasPackageCount && packages[0].Name == "eslint"
	if !hasPackageName {
		t.Fatalf("Unexpected check packages: %#v", packages)
	}
}

func assertManagePackagesDryRun(t *testing.T) {
	t.Helper()
	prependFakeCommand(t, "brew", strings.Replace(removalBrew, "jq 1", "jq 1.7", 1))
	t.Setenv("BREW_INFO", strings.Replace(removalInfo, `"version":"1"`, `"version":"1.7"`, 1))

	manageOutput := captureStdout(t, func() {
		if err := managePackages(manageCommandForTest(t, "--uninstall", "jq", "--tool", "homebrew", "--dry-run"), nil); err != nil {
			t.Fatalf("managePackages dry-run failed: %v", err)
		}
	})
	if strings.TrimSpace(manageOutput) != "HOMEBREW_NO_AUTOREMOVE=1 brew uninstall jq" {
		t.Fatalf("Dry-run output = %q, want brew uninstall jq", manageOutput)
	}
}

func TestPackageAndFormattingHelpers(t *testing.T) {
	packages := formattingPackageFixtures()
	assertPackageSortsByUsage(t, packages)
	assertFormatLastUsedNever(t)
	assertPackageDetailOutput(t)
}

func formattingPackageFixtures() []*core.PackageInfo {
	highLastUsed := time.Now().Add(-24 * time.Hour)
	return []*core.PackageInfo{
		{Name: "low", Tool: core.ToolNPM, UsageCount: 1, LastUsed: time.Now()},
		{Name: "high", Tool: core.ToolHomebrew, UsageCount: 5, LastUsed: highLastUsed},
	}
}

func assertPackageSortsByUsage(t *testing.T, packages []*core.PackageInfo) {
	t.Helper()

	sortPackages(packages)
	if packages[0].Name != "high" {
		t.Fatalf("sortPackages placed %q first, want high", packages[0].Name)
	}
}

func assertFormatLastUsedNever(t *testing.T) {
	t.Helper()

	if got := formatLastUsed(time.Time{}); got != "never" {
		t.Fatalf("formatLastUsed zero = %q, want never", got)
	}
}

func assertPackageDetailOutput(t *testing.T) {
	t.Helper()

	detailOutput := captureStderr(t, func() {
		browser := packageBrowser{detail: &core.PackageInfo{Name: "jq", Tool: core.ToolHomebrew, Version: "1.7", Path: "/tmp/jq"}}
		browser.printScreen(nil)
	})
	hasName := strings.Contains(detailOutput, "jq")
	hasVersion := strings.Contains(detailOutput, "Version:")
	hasDetail := hasName && hasVersion
	if !hasDetail {
		t.Fatalf("Unexpected package detail output:\n%s", detailOutput)
	}
	assertOutputContains(t, detailOutput, "Recorded uses: 0")
	assertOutputContains(t, detailOutput, "Last seen: No record")
}

func TestPackageRowsPreserveFourDigitSelections(t *testing.T) {
	packages := []*core.PackageInfo{{Name: "package-1000", Tool: core.ToolNPM}}
	rows := packageRows(packages, 999, nil, io.Discard)

	hasOneRow := len(rows) == 1
	hasSelection := hasOneRow && strings.HasPrefix(rows[0], "1000")
	if !hasSelection {
		t.Fatalf("packageRows() = %#v, want full selection number", rows)
	}
}

func TestPackageDependentsScopesAndDeduplicates(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "runtime", Tool: core.ToolHomebrew},
		{Name: "runtime", Tool: core.ToolNPM},
		{Name: "z-tool", Tool: core.ToolHomebrew, Dependencies: []string{"runtime", "runtime"}},
		{Name: "a-tool", Tool: core.ToolHomebrew, Dependencies: []string{"runtime"}},
		{Name: "node-tool", Tool: core.ToolNPM, Dependencies: []string{"runtime", "homebrew/runtime"}},
		{Name: "app", Tool: homebrewCaskTool, Dependencies: []string{"homebrew/runtime"}},
	}
	dependents := packageDependents(packages)
	if !slices.Equal(dependents["homebrew/runtime"], []string{"a-tool", "app", "node-tool", "z-tool"}) {
		t.Fatalf("Homebrew dependents = %v", dependents["homebrew/runtime"])
	}
	if len(dependents["npm/runtime"]) != 0 {
		t.Fatalf("npm dependents = %v", dependents["npm/runtime"])
	}
}

func TestPackageDependentsIncludesOnlyDirectInstalledRelationships(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "app", Tool: core.ToolHomebrew, Dependencies: []string{"library", "missing"}},
		{Name: "library", Tool: core.ToolHomebrew, Dependencies: []string{"runtime"}},
		{Name: "runtime", Tool: core.ToolHomebrew},
	}
	dependents := packageDependents(packages)
	if !slices.Equal(dependents["homebrew/runtime"], []string{"library"}) {
		t.Fatalf("runtime dependents = %v", dependents["homebrew/runtime"])
	}
	if _, exists := dependents["homebrew/missing"]; exists {
		t.Fatal("relationship created for an untracked package")
	}
}

func TestPackageDependentsResolvesQualifiedHomebrewTargets(t *testing.T) {
	packages := []*core.PackageInfo{
		{Name: "lib", Tool: core.ToolHomebrew},
		{Name: "helper", Tool: homebrewCaskTool},
		{Name: "npm-root", Tool: core.ToolNPM},
		{Name: "app", Tool: homebrewCaskTool, Dependencies: []string{
			"homebrew/vendor/tap/lib", "homebrew-cask/vendor/tap/helper", "npm/npm-root",
		}},
	}
	dependents := packageDependents(packages)
	for _, key := range []string{"homebrew/lib", "homebrew-cask/helper"} {
		if !slices.Equal(dependents[key], []string{"app"}) {
			t.Fatalf("qualified target %q has dependents %v", key, dependents[key])
		}
	}
	if len(dependents["npm/npm-root"]) != 0 {
		t.Fatal("unrelated manager accepted as Homebrew target")
	}
}

func TestUninstallGoBinaryRemovesBinaryAndState(t *testing.T) {
	config := setupTestHomeConfig(t)
	binaryPath, fingerprint := setupGoBinaryUninstallFixture(t, config)

	output := captureStderr(t, func() {
		pkg := &core.PackageInfo{
			Name:        "mytool",
			Tool:        core.ToolGo,
			Path:        binaryPath,
			Fingerprint: fingerprint,
		}
		approved := "Couldn’t check what needs mytool. Remove it anyway?"
		if err := uninstallPackage(pkg, approved); err != nil {
			t.Fatalf("uninstallPackage failed: %v", err)
		}
	})
	assertGoBinaryUninstallOutput(t, output)
	assertGoBinaryUninstallRemovedFile(t, binaryPath)
	assertGoBinaryUninstallRemovedState(t, config)
}

func setupGoBinaryUninstallFixture(t *testing.T, config *core.Config) (string, string) {
	t.Helper()

	binaryPath, fingerprint := writeFingerprintedGoBinary(t)
	addGoBinaryPackageState(t, config, binaryPath, fingerprint)
	return binaryPath, fingerprint
}

func writeFingerprintedGoBinary(t *testing.T) (string, string) {
	t.Helper()

	binaryPath := filepath.Join(t.TempDir(), "mytool")
	writeExecutableForTest(t, binaryPath, "#!/bin/bash\nexit 0\n")
	fingerprint, err := safefs.SHA256(binaryPath)
	if err != nil {
		t.Fatalf("Failed to fingerprint binary: %v", err)
	}
	return binaryPath, fingerprint
}

func addGoBinaryPackageState(t *testing.T, config *core.Config, binaryPath, fingerprint string) {
	t.Helper()

	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{
		Name:        "mytool",
		Tool:        core.ToolGo,
		Path:        binaryPath,
		Fingerprint: fingerprint,
	})
	closeTestStore(t, store)
}

func assertGoBinaryUninstallOutput(t *testing.T, output string) {
	t.Helper()

	if !strings.Contains(output, "mytool uninstalled") {
		t.Fatalf("Unexpected uninstall output: %q", output)
	}
}

func assertGoBinaryUninstallRemovedFile(t *testing.T, binaryPath string) {
	t.Helper()

	if _, err := os.Stat(binaryPath); !os.IsNotExist(err) {
		t.Fatalf("Expected binary removal, stat err=%v", err)
	}
}

func assertGoBinaryUninstallRemovedState(t *testing.T, config *core.Config) {
	t.Helper()

	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	if _, err := store.GetPackage(core.ToolGo, "mytool"); err == nil {
		t.Fatal("Expected package state to be removed")
	}
}

func TestInteractiveAndUninstallHelpers(t *testing.T) {
	pkg := &core.PackageInfo{Name: "jq", Tool: core.ToolHomebrew}
	assertSupportsPackageUninstall(t, pkg)
	assertBrowserScreenShowsUninstall(t, pkg)
}

func assertSupportsPackageUninstall(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	if !supportsUninstall(pkg) {
		t.Fatal("Expected homebrew package to support uninstall")
	}
	if supportsUninstall(&core.PackageInfo{Name: "unknown", Tool: "unknown"}) {
		t.Fatal("Expected unknown tool to reject uninstall")
	}
}

func assertBrowserScreenShowsUninstall(t *testing.T, pkg *core.PackageInfo) {
	t.Helper()

	browserOutput := captureStderr(t, func() {
		browser := packageBrowser{canUninstall: true, search: "j"}
		browser.printScreen([]*core.PackageInfo{pkg})
	})
	hasTitle := strings.Contains(browserOutput, "DIU Packages")
	hasUninstallHelp := strings.Contains(browserOutput, "u uninstall")
	screenOK := hasTitle && hasUninstallHelp
	if !screenOK {
		t.Fatalf("Unexpected browser screen:\n%s", browserOutput)
	}
}

func packagesCommandForTest(t *testing.T, args ...string) *command {
	t.Helper()
	cmd := newPackagesCommand()
	parseTestFlags(t, cmd, args...)
	return cmd
}

func checkCommandForTest(t *testing.T, args ...string) *command {
	t.Helper()
	cmd := &command{}
	var tool, search, unused, format string
	var limit int
	cmd.Flags().StringVarP(&tool, "tool", "t", "", "tool")
	cmd.Flags().StringVarP(&search, "search", "s", "", "search")
	cmd.Flags().StringVarP(&unused, "unused", "u", "", "unused")
	cmd.Flags().IntVarP(&limit, "limit", "n", defaultListLimit, "limit")
	cmd.Flags().StringVarP(&format, "format", "f", formatTable, "format")
	parseTestFlags(t, cmd, args...)
	return cmd
}

func manageCommandForTest(t *testing.T, args ...string) *command {
	t.Helper()
	cmd := &command{}
	var tool, search, uninstall string
	var shouldAssumeYes, shouldDryRun bool
	cmd.Flags().StringVarP(&tool, "tool", "t", "", "tool")
	cmd.Flags().StringVarP(&search, "search", "s", "", "search")
	cmd.Flags().StringVar(&uninstall, "uninstall", "", "uninstall")
	yesDefault := false
	shouldDryRunDefault := false
	cmd.Flags().BoolVarP(&shouldAssumeYes, "yes", "y", yesDefault, "yes")
	cmd.Flags().BoolVar(&shouldDryRun, "dry-run", shouldDryRunDefault, "dry run")
	parseTestFlags(t, cmd, args...)
	return cmd
}

func TestRunHomebrewUninstallInvalidName(t *testing.T) {
	err := runUninstall(&core.PackageInfo{Name: "../evil", Tool: core.ToolHomebrew})
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
}

func TestRunCommandKeepsActionOutputOffStdout(t *testing.T) {
	var runErr error
	var stderr string
	stdout := captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			runErr = runCommand("printf", "%s", "manager output")
		})
	})
	if runErr != nil {
		t.Fatalf("runCommand failed: %v", runErr)
	}
	cleanStdout := stdout == ""
	hasStderr := stderr == "manager output"
	streamsOK := cleanStdout && hasStderr
	if !streamsOK {
		t.Fatalf("streams = stdout %q, stderr %q", stdout, stderr)
	}
}

func TestRunHomebrewUninstallSuccess(t *testing.T) {
	prependFakeCommand(t, "brew", "#!/bin/sh\nexit 0\n")
	if err := runUninstall(&core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunHomebrewUninstallCask(t *testing.T) {
	prependFakeCommand(t, "brew", "#!/bin/sh\necho \"$@\" >&2\nexit 0\n")
	if err := runUninstall(&core.PackageInfo{Name: "vlc", Tool: homebrewCaskTool}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunHomebrewUninstallCommandFails(t *testing.T) {
	prependFakeCommand(t, "brew", "#!/bin/sh\nexit 7\n")
	if err := runUninstall(&core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew}); err == nil {
		t.Fatal("expected non-zero exit error")
	}
}

func TestRunNPMUninstallInvalidName(t *testing.T) {
	if err := runUninstall(&core.PackageInfo{Name: "foo;rm", Tool: core.ToolNPM}); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestRunNPMUninstallSuccess(t *testing.T) {
	prependFakeCommand(t, "npm", "#!/bin/sh\nexit 0\n")
	if err := runUninstall(&core.PackageInfo{Name: "typescript", Tool: core.ToolNPM}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunNPMUninstallCommandFails(t *testing.T) {
	prependFakeCommand(t, "npm", "#!/bin/sh\nexit 1\n")
	if err := runUninstall(&core.PackageInfo{Name: "typescript", Tool: core.ToolNPM}); err == nil {
		t.Fatal("expected non-zero exit error")
	}
}

func TestRunPipUninstallFallsBackToPip3(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	prependFakeCommand(t, pip3CommandName, "#!/bin/sh\nexit 0\n")
	if err := runUninstall(&core.PackageInfo{Name: "ruff", Tool: core.ToolPip}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunPipUninstallPrefersPip3(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	writeExecutableForTest(t, filepath.Join(binDir, pipCommandName), "#!/bin/sh\nexit 12\n")
	writeExecutableForTest(t, filepath.Join(binDir, pip3CommandName), "#!/bin/sh\nexit 0\n")

	if err := runUninstall(&core.PackageInfo{Name: "ruff", Tool: core.ToolPip}); err != nil {
		t.Fatalf("expected pip3 to be selected, got %v", err)
	}
}

func TestRunUninstallGoBinary(t *testing.T) {
	binPath, pkg := goBinaryPackageForUninstall(t)

	if err := runUninstall(pkg); err != nil {
		t.Fatalf("runUninstall failed: %v", err)
	}
	assertPathRemoved(t, binPath)
}

func goBinaryPackageForUninstall(t *testing.T) (string, *core.PackageInfo) {
	t.Helper()

	dir := t.TempDir()
	binPath := filepath.Join(dir, "mytool")
	writeExecutableForTest(t, binPath, "#!/bin/sh\nexit 0\n")
	fingerprint, err := safefs.SHA256(binPath)
	if err != nil {
		t.Fatalf("Failed to fingerprint binary: %v", err)
	}
	return binPath, &core.PackageInfo{
		Name:        "mytool",
		Tool:        core.ToolGoBinary,
		Path:        binPath,
		Fingerprint: fingerprint,
	}
}

func assertPathRemoved(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removed, stat err: %v", err)
	}
}

func TestRunUninstallUnsupportedTool(t *testing.T) {
	pkg := &core.PackageInfo{Name: "foo", Tool: "bogus"}
	if err := runUninstall(pkg); err == nil {
		t.Fatal("expected unsupported error")
	}
}

func TestRunUninstallHomebrewDispatch(t *testing.T) {
	prependFakeCommand(t, "brew", "#!/bin/sh\nexit 0\n")
	pkg := &core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew}
	if err := runUninstall(pkg); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunUninstallHomebrewCaskDispatch(t *testing.T) {
	prependFakeCommand(t, "brew", "#!/bin/sh\nexit 0\n")
	pkg := &core.PackageInfo{Name: "vlc", Tool: homebrewCaskTool}
	if err := runUninstall(pkg); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunUninstallNPMDispatch(t *testing.T) {
	prependFakeCommand(t, "npm", "#!/bin/sh\nexit 0\n")
	pkg := &core.PackageInfo{Name: "typescript", Tool: core.ToolNPM}
	if err := runUninstall(pkg); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunUninstallAdditionalPackageManagerDispatch(t *testing.T) {
	for _, tt := range additionalPackageManagerUninstallCases {
		t.Run(tt.name, func(t *testing.T) {
			assertRunUninstallDispatch(t, tt)
		})
	}
}

type packageManagerUninstallCase struct {
	name        string
	commandName string
	pkg         core.PackageInfo
}

var additionalPackageManagerUninstallCases = []packageManagerUninstallCase{
	{name: "pnpm", commandName: pnpmCommandName, pkg: core.PackageInfo{Name: "tsx", Tool: core.ToolPNPM}},
	{name: "bun", commandName: bunCommandName, pkg: core.PackageInfo{Name: "prettier", Tool: core.ToolBun}},
	{name: "pip", commandName: pip3CommandName, pkg: core.PackageInfo{Name: "ruff", Tool: core.ToolPip}},
	{name: "uv", commandName: uvCommandName, pkg: core.PackageInfo{Name: "black", Tool: core.ToolUV}},
}

func assertRunUninstallDispatch(t *testing.T, tt packageManagerUninstallCase) {
	t.Helper()

	prependFakeCommand(t, tt.commandName, "#!/bin/sh\nexit 0\n")
	if err := runUninstall(&tt.pkg); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestRunUninstallGoMissingPathReturnsError(t *testing.T) {
	pkg := &core.PackageInfo{Name: "ghost", Tool: core.ToolGo, Path: ""}
	if err := runUninstall(pkg); err == nil {
		t.Fatal("expected error for missing path")
	}
}

func TestRemoveGoBinaryFailsForMissingPath(t *testing.T) {
	pkg := &core.PackageInfo{Name: "ghost", Tool: core.ToolGo, Path: ""}
	if err := removeGoBinary(pkg); err == nil {
		t.Fatal("expected validation error for empty path")
	}
}

func TestRemoveGoBinaryRejectsChangedExecutable(t *testing.T) {
	binaryPath, fingerprint := changedGoBinaryForRemoval(t)
	pkg := &core.PackageInfo{
		Name:        "tool",
		Tool:        core.ToolGoBinary,
		Path:        binaryPath,
		Fingerprint: fingerprint,
	}

	err := removeGoBinary(pkg)
	assertRemoveGoBinaryRejected(t, err, "changed since the last scan")
	assertPathStillExists(t, binaryPath, "changed binary")
}

func changedGoBinaryForRemoval(t *testing.T) (string, string) {
	t.Helper()

	binaryPath := filepath.Join(t.TempDir(), "tool")
	writeExecutableForTest(t, binaryPath, "#!/bin/sh\nexit 0\n")
	fingerprint, err := safefs.SHA256(binaryPath)
	if err != nil {
		t.Fatalf("Failed to fingerprint binary: %v", err)
	}
	writeExecutableForTest(t, binaryPath, "#!/bin/sh\nexit 1\n")
	return binaryPath, fingerprint
}

func assertRemoveGoBinaryRejected(t *testing.T, err error, message string) {
	t.Helper()

	rejected := err != nil && strings.Contains(err.Error(), message)
	if !rejected {
		t.Fatalf("removeGoBinary error = %v", err)
	}
}

func assertPathStillExists(t *testing.T, path, label string) {
	t.Helper()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s should remain: %v", label, err)
	}
}

func TestRemoveGoBinaryRequiresScanFingerprint(t *testing.T) {
	binaryPath := filepath.Join(t.TempDir(), "tool")
	writeExecutableForTest(t, binaryPath, "#!/bin/sh\nexit 0\n")
	pkg := &core.PackageInfo{Name: "tool", Tool: core.ToolGoBinary, Path: binaryPath}

	err := removeGoBinary(pkg)
	missingFingerprintRejected := err != nil && strings.Contains(err.Error(), "run diu scan")
	if !missingFingerprintRejected {
		t.Fatalf("removeGoBinary error = %v", err)
	}
	if _, err := os.Stat(binaryPath); err != nil {
		t.Fatalf("unfingerprinted binary should remain: %v", err)
	}
}

func TestRemoveUninstalledPackageState(t *testing.T) {
	config := setupTestHomeConfig(t)
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew})
	closeTestStore(t, store)

	pkg := &core.PackageInfo{Name: "ripgrep", Tool: core.ToolHomebrew}
	if err := removeUninstalledPackageState(pkg); err != nil {
		t.Fatalf("removeUninstalledPackageState failed: %v", err)
	}
}

const removalBrew = `#!/bin/sh
case "$1" in
 --cellar|--caskroom) echo "$BREW_ROOT";;
 list) if [ "$2" = --formula ]; then printf 'jq 1\noniguruma 1\nnode 1\n'; fi;;
 info) printf '%s\n' "$BREW_INFO";;
 uses) if [ "$4" = oniguruma ]; then echo jq; fi;;
 uninstall) echo "$HOMEBREW_NO_AUTOREMOVE:$*" >> "$REMOVALS";;
 *) exit 2;;
esac
`
const removalInfo = `{"formulae":[
{"name":"jq","installed":[{"version":"1","runtime_dependencies":[{"full_name":"oniguruma","declared_directly":true}]}]},
{"name":"oniguruma","installed":[{"version":"1","runtime_dependencies":[]}]},
{"name":"node","installed":[{"version":"1","runtime_dependencies":[]}]}],"casks":[]}`

const (
	assumeRemoval  = true
	previewRemoval = true
	allowRemoval   = true
)

func removalFixture(t *testing.T) string {
	t.Helper()
	config := setupTestHomeConfig(t)
	t.Setenv("PATH", t.TempDir())
	prependFakeCommand(t, "brew", removalBrew)
	marker := filepath.Join(t.TempDir(), "calls")
	t.Setenv("REMOVALS", marker)
	t.Setenv("BREW_INFO", removalInfo)
	root := brewRootFixture(t)
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	for _, name := range []string{"jq", "oniguruma", "node"} {
		updateTestPackage(t, store, &core.PackageInfo{Name: name, Tool: core.ToolHomebrew, Version: "1", UsageCount: 3, Path: filepath.Join(root, name)})
	}
	return marker
}

func TestRemovalBlockedOutsideSearch(t *testing.T) {
	marker := removalFixture(t)
	output := runPackageBrowserForTest(t, "/oniguruma\x1b[Buq", allowRemoval)
	assertOutputContains(t, output, "Can’t remove oniguruma. jq needs it.")
	assertOutputOmits(t, output, "[y/N]")
	assertFileMissing(t, marker)
}

func TestRemovalUnknown(t *testing.T) {
	marker := removalFixture(t)
	t.Setenv("BREW_INFO", "{}")
	output := runPackageBrowserForTest(t, "/node\x1b[Bu\nq", allowRemoval)
	assertOutputContains(t, output, "Couldn’t check what needs node. Remove it anyway?")
	assertOutputContains(t, output, "[y/N]")
	assertFileMissing(t, marker)
}

func TestRemovalDryRun(t *testing.T) {
	marker := removalFixture(t)
	for _, name := range []string{"oniguruma", "node"} {
		if name == "node" {
			t.Setenv("BREW_INFO", "{}")
		}
		var refusal error
		output := captureStdout(t, func() { refusal = uninstallByName(name, "", !assumeRemoval, previewRemoval) })
		unsafePreview := refusal == nil || output != ""
		if unsafePreview {
			t.Fatalf("unsafe preview %q, %v", output, refusal)
		}
		assertFileMissing(t, marker)
	}
}

func TestRemovalAssumeYes(t *testing.T) {
	marker := removalFixture(t)
	if err := uninstallByName("oniguruma", "", assumeRemoval, !previewRemoval); err == nil {
		t.Fatal("removed dependency")
	}
	t.Setenv("BREW_INFO", "{}")
	err := uninstallByName("node", "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("removed without check")
	}
	assertOutputContains(t, err.Error(), "Open diu manage to decide.")
	assertFileMissing(t, marker)
	t.Setenv("BREW_INFO", removalInfo)
	if err := uninstallByName("jq", "", assumeRemoval, !previewRemoval); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalHomebrewKeepsDependencies(t *testing.T) {
	t.Setenv("HOMEBREW_NO_AUTOREMOVE", "0")
	for _, tool := range []string{core.ToolHomebrew, homebrewCaskTool} {
		path := filepath.Join(t.TempDir(), "library")
		t.Setenv("LIBRARY", path)
		if err := os.WriteFile(path, []byte("installed"), 0600); err != nil {
			t.Fatal(err)
		}
		prependFakeCommand(t, "brew", `#!/bin/sh
if [ "$HOMEBREW_NO_AUTOREMOVE" != 1 ]; then echo removed > "$LIBRARY"; fi
`)
		if err := runUninstall(&core.PackageInfo{Tool: tool, Name: "jq"}); err != nil {
			t.Fatal(err)
		}
		assertFileContents(t, path, "installed")
		if os.Getenv("HOMEBREW_NO_AUTOREMOVE") != "0" {
			t.Fatal("parent changed")
		}
	}
}

func nodeInstall(t *testing.T, name string) string {
	t.Helper()
	root := removalFixtureDir(t)
	t.Setenv("ACTIVE_ROOT", root)
	path := filepath.Join(root, name)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"name":%q,"version":"1"}`, name)
	if err := os.WriteFile(filepath.Join(path, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func nodeRemovalFixture(t *testing.T, name string) (*core.Config, *core.PackageInfo) {
	t.Helper()
	config := setupTestHomeConfig(t)
	t.Setenv("REMOVALS", filepath.Join(t.TempDir(), "calls"))
	t.Setenv("NODE_APP", name)
	prependFakeCommand(t, "npm", `#!/bin/sh
case "$1" in
 root) echo "$ACTIVE_ROOT";;
 list) printf '{"dependencies":{"%s":{"version":"1"}}}' "$NODE_APP";;
 uninstall) echo "$*" >> "$REMOVALS";;
 *) exit 2;;
esac
`)
	pkg := &core.PackageInfo{Tool: core.ToolNPM, Name: name, Version: "1", Path: nodeInstall(t, name), UsageCount: 7}
	store := openTestStore(t, config)
	updateTestPackage(t, store, pkg)
	closeTestStore(t, store)
	return config, pkg
}

func TestRemovalChangedGlobalRoot(t *testing.T) {
	config, pkg := nodeRemovalFixture(t, "typescript")
	browser := packageBrowser{canUninstall: true}
	if err := browser.openUninstall(pkg); err != nil {
		t.Fatal(err)
	}
	if browser.pendingUninstall == nil {
		t.Fatal(browser.notice)
	}
	other := nodeInstall(t, "typescript")
	acceptRemoval(t, &browser)
	assertFileMissing(t, os.Getenv("REMOVALS"))
	assertOutputContains(t, browser.notice, "Run diu scan again")
	verifySwitchedInstall(t, config, pkg, other)
}

func verifySwitchedInstall(t *testing.T, config *core.Config, pkg *core.PackageInfo, other string) {
	t.Helper()
	err := uninstallByName(pkg.Name, "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("accepted other install")
	}
	assertOutputContains(t, err.Error(), "Run diu scan again")
	output := runPackageBrowserForTest(t, "uq", allowRemoval)
	assertOutputContains(t, output, "Run diu scan again")
	assertFileMissing(t, os.Getenv("REMOVALS"))
	assertBothInstalls(t, config, pkg, other)
}

func assertBothInstalls(t *testing.T, config *core.Config, pkg *core.PackageInfo, other string) {
	t.Helper()
	for _, path := range []string{pkg.Path, other} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	store := openTestStore(t, config)
	defer closeTestStore(t, store)
	current, err := store.GetPackage(pkg.Tool, pkg.Name)
	if err != nil {
		t.Fatal(err)
	}
	if current.UsageCount != 7 {
		t.Fatal("lost history")
	}
}

func TestRemovalChangesAfterPrompt(t *testing.T) {
	marker := removalFixture(t)
	t.Setenv("BREW_INFO", "{}")
	browser := packageBrowser{canUninstall: true}
	pkg := &core.PackageInfo{Name: "node", Tool: core.ToolHomebrew, Version: "1", Path: filepath.Join(os.Getenv("BREW_ROOT"), "node")}
	if err := browser.openUninstall(pkg); err != nil {
		t.Fatal(err)
	}
	recordPossibleUser(t)
	acceptRemoval(t, &browser)
	assertFileMissing(t, marker)
	output := captureStderr(t, func() {
		if err := browser.render([]*core.PackageInfo{pkg}); err != nil {
			t.Fatal(err)
		}
	})
	assertOutputContains(t, output, "cli")
	assertOutputContains(t, output, "[y/N]")
	t.Setenv("BREW_INFO", strings.Replace(removalInfo, "oniguruma", "node", 1))
	acceptRemoval(t, &browser)
	assertFileMissing(t, marker)
	assertOutputContains(t, browser.notice, "jq needs it")
}

func acceptRemoval(t *testing.T, browser *packageBrowser) {
	t.Helper()
	if browser.pendingUninstall == nil {
		t.Fatalf("uninstall dialog did not open: %s", browser.notice)
	}
	if err := browser.handleConfirmation("y"); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalUnreadableDirectory(t *testing.T) {
	marker := removalFixture(t)
	config, err := core.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	bin := brewNodeFixture(t, os.Getenv("BREW_ROOT"))
	unreadable := filepath.Join(bin, "node")
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew}
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolHomebrew: {bin, unreadable}}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	assertNodeRemovalRefused(t, "Couldn’t check what needs node")
	writeExecutableForTest(t, filepath.Join(bin, "mycli"), "#!"+unreadable+"\n")
	assertNodeRemovalRefused(t, "mycli needs it")
	assertFileMissing(t, marker)
}

func assertNodeRemovalRefused(t *testing.T, reason string) {
	t.Helper()
	output := runPackageBrowserForTest(t, "/node\x1b[Buq", allowRemoval)
	assertOutputContains(t, output, reason)
	err := uninstallByName("node", "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("unexpected removal")
	}
	assertOutputContains(t, err.Error(), reason)
}

func TestRemovalChangedGoBinary(t *testing.T) {
	setupTestHomeConfig(t)
	path, old := changedGoBinaryForRemoval(t)
	pkg := &core.PackageInfo{Tool: core.ToolGoBinary, Name: "tool", Path: path, Fingerprint: old}
	browser := packageBrowser{canUninstall: true}
	if err := browser.openUninstall(pkg); err != nil {
		t.Fatal(err)
	}
	if browser.pendingUninstall != nil {
		t.Fatal("offered to remove changed file")
	}
	assertOutputContains(t, browser.notice, "Run diu scan again")
}

func TestRemovalFailureKeepsState(t *testing.T) {
	marker := removalFixture(t)
	prependFakeCommand(t, "brew", strings.Replace(removalBrew, `>> "$REMOVALS"`, `>> "$REMOVALS"; exit 2`, 1))
	if err := uninstallByName("jq", "", assumeRemoval, !previewRemoval); err == nil {
		t.Fatal("ignored failure")
	}
	assertFileContents(t, marker, "1:uninstall jq\n")
	pkg, err := findNamedPackage("jq", "")
	if err != nil {
		t.Fatal(err)
	}
	if pkg.UsageCount != 3 {
		t.Fatal("lost usage")
	}
}

func TestRemovalPossibleUserAfterPrompt(t *testing.T) {
	marker := removalFixture(t)
	t.Setenv("BREW_INFO", "{}")
	browser := packageBrowser{canUninstall: true}
	pkg := &core.PackageInfo{Name: "node", Tool: core.ToolHomebrew, Version: "1", Path: filepath.Join(os.Getenv("BREW_ROOT"), "node")}
	if err := browser.openUninstall(pkg); err != nil {
		t.Fatal(err)
	}
	prependFakeCommand(t, "brew", strings.Replace(removalBrew, "= oniguruma", "= node", 1))
	acceptRemoval(t, &browser)
	assertFileMissing(t, marker)
	if browser.pendingUninstall != pkg {
		t.Fatal("changed warning did not reopen the dialog")
	}
	assertOutputContains(t, browser.removalPrompt, "jq")
}

func TestPackageDetailRequirementStates(t *testing.T) {
	t.Setenv("DIU_COLOR", "never")
	pkg := &core.PackageInfo{Tool: core.ToolHomebrew, Name: "oniguruma"}
	browser := packageBrowser{detail: pkg}
	unknown := captureStderr(t, func() { browser.printScreen(nil) })
	assertOutputContains(t, unknown, "Depends on: Unknown")
	assertOutputContains(t, unknown, "Required by: No known dependents")
	pkg.Dependencies = []string{}
	browser.dependents = map[string][]string{"homebrew/oniguruma": {"jq"}}
	empty := captureStderr(t, func() { browser.printScreen(nil) })
	assertOutputContains(t, empty, "Depends on: None reported")
	assertOutputContains(t, empty, "Required by: jq")
}

func recordPossibleUser(t *testing.T) {
	config, err := core.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	store := openTestStore(t, config)
	updateTestPackage(t, store, &core.PackageInfo{Name: "cli", Tool: core.ToolNPM, Dependencies: []string{"homebrew/node"}})
	closeTestStore(t, store)

}

func brewRootFixture(t *testing.T) string {
	t.Helper()
	root := removalFixtureDir(t)
	t.Setenv("BREW_ROOT", root)
	for _, name := range []string{"node", "oniguruma", "jq", "app", "other"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func removalFixtureDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRemovalChangedBrewRoot(t *testing.T) {
	marker := removalFixture(t)
	brewRootFixture(t)
	err := uninstallByName("jq", "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("wrong brew installation removed")
	}
	assertOutputContains(t, err.Error(), "Run diu scan again")
	assertFileMissing(t, marker)
}

func TestRemovalMixedHomebrewEvidence(t *testing.T) {
	marker := removalFixture(t)
	info := strings.Replace(removalInfo, `"declared_directly":true}`, `"declared_directly":true},{"full_name":"node"}`, 1)
	t.Setenv("BREW_INFO", info)
	err := uninstallByName("node", "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("partial dependencies authorized removal")
	}
	assertOutputContains(t, err.Error(), "Open diu manage")
	err = uninstallByName("oniguruma", "", assumeRemoval, !previewRemoval)
	if err == nil {
		t.Fatal("lost confirmed dependency")
	}
	assertOutputContains(t, err.Error(), "jq needs it")
	assertFileMissing(t, marker)
}

func TestRemovalShadowedLauncher(t *testing.T) {
	marker := removalFixture(t)
	config, err := core.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	first := executableFixtureDir(t, "cli")
	bin := brewNodeFixture(t, os.Getenv("BREW_ROOT"))
	writeExecutableForTest(t, filepath.Join(bin, "cli"), "#!"+filepath.Join(bin, "node")+"\n")
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew}
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolHomebrew: {first, bin}}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	assertNodeRemovalRefused(t, "cli needs it")
	assertFileMissing(t, marker)
}

func TestRemovalFindsRubyGemsInterpreterUsers(t *testing.T) {
	config, _ := gemExecutableFixture(t)
	ruby := os.Getenv("DIU_GEM_RUBY")
	bin := filepath.Dir(ruby)
	root := filepath.Join(removalFixtureDir(t), "Cellar", "ruby")
	provider := filepath.Join(root, "1", "bin", "ruby")
	moveRubyIntoFormula(t, ruby, provider)
	writeGemExecutableWrappers(t, bin, "/usr/bin/env ruby")
	config.Monitoring.EnabledTools = append(config.Monitoring.EnabledTools, core.ToolHomebrew)
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolHomebrew: {bin}}
	pkg := &core.PackageInfo{Tool: core.ToolHomebrew, Name: "ruby", Path: root, Version: "1"}
	users, _ := interpreterUsers(config, pkg, []*core.PackageInfo{pkg})
	if !slices.Contains(users, "cli-tools") {
		t.Fatalf("Ruby removal missed dependent CLI: %v", users)
	}
}

func moveRubyIntoFormula(t *testing.T, ruby, provider string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(provider), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ruby, provider); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(provider, ruby); err != nil {
		t.Fatal(err)
	}
}

func brewNodeFixture(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "node", "1", "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeExecutableForTest(t, filepath.Join(dir, "node"), "node")
	bin := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "node"), filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestRemovalUnownedShim(t *testing.T) {
	marker := removalFixture(t)
	config, err := core.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	bin := executableFixtureDir(t, "node")
	writeExecutableForTest(t, filepath.Join(bin, "mycli"), "#!"+filepath.Join(bin, "node")+"\n")
	config.Monitoring.EnabledTools = []string{core.ToolHomebrew}
	config.Monitoring.Filesystem.WatchPaths = map[string][]string{core.ToolHomebrew: {bin}}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	assertNodeRemovalRefused(t, "Couldn’t check what needs node")
	assertFileMissing(t, marker)
}
