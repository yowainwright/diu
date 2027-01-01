package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/dx"
	"github.com/yowainwright/diu/internal/helpers"
	"github.com/yowainwright/diu/internal/monitors"
	"github.com/yowainwright/diu/internal/safefs"
	"github.com/yowainwright/diu/internal/storage"
)

type packageListOptions struct {
	Directory string
	Tool      string
	Search    string
	Unused    string
	Limit     int
	Format    string
}

type removalConfirmation struct{ warning string }

type bunLauncher struct {
	path   string
	target string
	info   os.FileInfo
}

func listPackages(cmd *command, _ []string) error {
	if err := validateReportFormat(cmd); err != nil {
		return err
	}
	packages, err := loadTrackedPackages(cmd)
	if err != nil {
		return err
	}
	filtered, err := filterTrackedUnused(cmd, packages)
	if err != nil {
		return err
	}
	if flagString(cmd, "format") == formatJSON {
		return printPackageJSON(cliOutput(), filtered)
	}
	printTrackedPackageList(packages, filtered)
	return nil
}

func printTrackedPackageList(packages, filtered []*core.PackageInfo) {
	if len(packages) == 0 {
		printNoTrackedPackages()
		return
	}
	if len(filtered) == 0 {
		printNoUnusedPackages()
		return
	}
	printTrackedPackages(filtered)
}

func filterTrackedUnused(cmd *command, packages []*core.PackageInfo) ([]*core.PackageInfo, error) {
	unusedStr := flagString(cmd, "unused")
	if unusedStr == "" {
		return packages, nil
	}
	duration, err := parseDuration(unusedStr)
	if err != nil {
		return nil, fmt.Errorf("invalid duration: %w", err)
	}
	cutoff := time.Now().Add(-duration)
	return trackedPackagesUnusedBefore(packages, cutoff), nil
}

func loadTrackedPackages(cmd *command) ([]*core.PackageInfo, error) {
	store, err := openStore()
	if err != nil {
		return nil, err
	}
	defer closeStore(store)

	tool, _ := cmd.Flags().GetString("tool")
	packages, err := packageListForTool(store, tool)
	if err != nil {
		return nil, err
	}
	sortPackages(packages)
	return packages, nil
}

func packageListForTool(store storage.Storage, tool string) ([]*core.PackageInfo, error) {
	tool = core.NormalizeToolName(tool)
	packages, err := store.GetPackages(tool)
	if err != nil {
		return nil, fmt.Errorf("failed to get packages: %w", err)
	}
	return packages, nil
}

func printNoTrackedPackages() {
	out := cliOutput()
	out.Println(out.StyleData(dx.Info, "No packages tracked"))
}

func trackedPackagesUnusedBefore(packages []*core.PackageInfo, cutoff time.Time) []*core.PackageInfo {
	var filtered []*core.PackageInfo
	for _, pkg := range packages {
		if pkg.LastUsed.Before(cutoff) {
			filtered = append(filtered, pkg)
		}
	}
	return filtered
}

func printNoUnusedPackages() {
	out := cliOutput()
	out.Println(out.StyleData(dx.Success, "No unused packages found"))
}

func printTrackedPackages(packages []*core.PackageInfo) {
	out := cliOutput()
	out.Println(out.StyleData(dx.Accent, "Tracked Packages"))
	out.Println()
	currentTool := ""
	for _, pkg := range packages {
		currentTool = printTrackedPackageGroup(out, currentTool, pkg)
		printTrackedPackage(out, pkg)
	}
}

func printTrackedPackageGroup(out *dx.Out, currentTool string, pkg *core.PackageInfo) string {
	if pkg.Tool == currentTool {
		return currentTool
	}
	out.Println()
	out.Println(out.StyleData(dx.Accent, pkg.Tool))
	return pkg.Tool
}

func printTrackedPackage(out *dx.Out, pkg *core.PackageInfo) {
	out.Printf("  %s", pkg.Name)
	if pkg.Version != "" {
		out.Printf(" (%s)", pkg.Version)
	}
	lastUsed := "never"
	if !pkg.LastUsed.IsZero() {
		lastUsed = pkg.LastUsed.Format("2006-01-02")
	}
	out.Printf(" - used %d times, last: %s\n", pkg.UsageCount, lastUsed)
}

func checkPackages(cmd *command, args []string) error {
	if err := validateListFlags(cmd); err != nil {
		return err
	}
	opts := checkPackageOptions(cmd, args)
	if shouldUseInteractive(cmd, args) {
		canUninstall := false
		return runPackageBrowser(canUninstall, "")
	}

	packages, dependents, err := loadFilteredPackages(opts)
	if err != nil {
		return err
	}
	return printPackageList(packages, opts.Format, dependents)
}

func checkPackageOptions(cmd *command, args []string) packageListOptions {
	opts := packageListOptions{
		Tool:   flagString(cmd, "tool"),
		Search: flagString(cmd, "search"),
		Unused: flagString(cmd, "unused"),
		Limit:  flagInt(cmd, "limit"),
		Format: flagString(cmd, "format"),
	}
	if opts.Search == "" {
		if len(args) > 0 {
			opts.Search = strings.Join(args, " ")
		}
	}
	return opts
}

func managePackages(cmd *command, args []string) error {
	opts := managePackageOptions(cmd, args)
	if opts.uninstallName != "" {
		if flagBool(cmd, "cwd") {
			return fmt.Errorf("--cwd applies to the usage view")
		}
		return uninstallByName(opts.uninstallName, opts.tool, opts.shouldAssumeYes, opts.shouldDryRun)
	}
	directory, err := packageDirectory(cmd)
	if err != nil {
		return err
	}

	if shouldUseInteractive(cmd, args) {
		canUninstall := true
		return runPackageBrowser(canUninstall, directory)
	}
	return printManagedPackageList(opts, directory)
}

func printManagedPackageList(opts managePackageOpts, directory string) error {
	packages, dependents, err := loadFilteredPackages(packageListOptions{
		Directory: directory,
		Tool:      opts.tool,
		Search:    opts.search,
		Limit:     defaultListLimit,
		Format:    formatTable,
	})
	if err != nil {
		return err
	}
	return printPackageList(packages, formatTable, dependents)
}

func packageDirectory(cmd *command) (string, error) {
	if !flagBool(cmd, "cwd") {
		return "", nil
	}
	directory, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("find current directory: %w", err)
	}
	return filepath.EvalSymlinks(directory)
}

type managePackageOpts struct {
	tool            string
	search          string
	uninstallName   string
	shouldAssumeYes bool
	shouldDryRun    bool
}

func managePackageOptions(cmd *command, args []string) managePackageOpts {
	opts := managePackageOpts{
		tool:            flagString(cmd, "tool"),
		search:          flagString(cmd, "search"),
		uninstallName:   flagString(cmd, "uninstall"),
		shouldAssumeYes: flagBool(cmd, "yes"),
		shouldDryRun:    flagBool(cmd, "dry-run"),
	}
	applyManageArgs(&opts, args)
	return opts
}

func applyManageArgs(opts *managePackageOpts, args []string) {
	if len(args) == 0 {
		return
	}
	if opts.search == "" {
		if opts.uninstallName == "" {
			opts.search = strings.Join(args, " ")
		}
	}
	if opts.uninstallName != "" {
		return
	}
	if opts.shouldAssumeYes {
		opts.uninstallName = strings.Join(args, " ")
	}
}

func shouldUseInteractive(cmd *command, args []string) bool {
	if len(args) > 0 {
		return false
	}
	if !isTerminal() {
		return false
	}
	used := false
	cmd.Flags().Visit(func(flag *flag) {
		if flag.Name != "cwd" {
			used = true
		}
	})
	return !used
}

func loadFilteredPackages(opts packageListOptions) ([]*core.PackageInfo, map[string][]string, error) {
	store, err := openStore()
	if err != nil {
		return nil, nil, err
	}
	defer closeStore(store)

	packages, dependents, err := packageView(store, opts.Directory)
	if err != nil {
		return nil, nil, err
	}
	filtered, err := filterPackages(packages, opts)
	if err != nil {
		return nil, nil, err
	}
	sortPackages(filtered)
	return applyPackageLimit(filtered, opts.Limit), dependents, nil
}

func packageView(store *storage.JSONStorage, directory string) ([]*core.PackageInfo, map[string][]string, error) {
	packages, err := packageListForTool(store, "")
	if err != nil {
		return nil, nil, err
	}
	dependents := packageDependents(packages)
	if directory == "" {
		return packages, dependents, nil
	}
	scoped, err := packagesForDirectory(store, packages, directory)
	return scoped, dependents, err
}

func packagesForDirectory(store *storage.JSONStorage, packages []*core.PackageInfo, directory string) ([]*core.PackageInfo, error) {
	usage, err := store.PackagesUsedIn(directory)
	if err != nil {
		return nil, err
	}
	var scoped []*core.PackageInfo
	for _, pkg := range packages {
		used, found := usage[pkg.Tool][pkg.Name]
		if !found {
			continue
		}
		pkg.UsageCount = used.UsageCount
		pkg.LastUsed = used.LastUsed
		scoped = append(scoped, pkg)
	}
	return scoped, nil
}

func applyPackageLimit(packages []*core.PackageInfo, limit int) []*core.PackageInfo {
	if limit <= 0 {
		return packages
	}
	if len(packages) <= limit {
		return packages
	}
	return packages[:limit]
}

func packageDependents(packages []*core.PackageInfo) map[string][]string {
	installed := make(map[string]*core.PackageInfo, len(packages))
	for _, pkg := range packages {
		installed[pkg.Tool+"/"+pkg.Name] = pkg
	}
	dependents := make(map[string][]string)
	for _, pkg := range packages {
		addPackageDependents(installed, dependents, pkg)
	}
	for key, names := range dependents {
		slices.Sort(names)
		dependents[key] = slices.Compact(names)
	}
	return dependents
}

func addPackageDependents(installed map[string]*core.PackageInfo, dependents map[string][]string, pkg *core.PackageInfo) {
	for _, name := range pkg.Dependencies {
		key := packageDependencyKey(pkg.Tool, name, installed)
		if key != "" {
			dependents[key] = append(dependents[key], pkg.Name)
		}
	}
}

func packageDependencyKey(tool, name string, installed map[string]*core.PackageInfo) string {
	tool, name = packageDependencyTarget(tool, name)
	key := tool + "/" + name
	if installed[key] != nil {
		return key
	}
	isHomebrew := tool == core.ToolHomebrew || tool == homebrewCaskTool
	if isHomebrew {
		name = name[strings.LastIndex(name, "/")+1:]
		key = tool + "/" + name
		if installed[key] != nil {
			return key
		}
	}
	return ""
}

func packageDependencyTarget(tool, name string) (string, string) {
	if nodeManager(tool) {
		formula, ok := strings.CutPrefix(name, "homebrew/")
		if !ok {
			return "", ""
		}
		return core.ToolHomebrew, formula
	}
	if tool != homebrewCaskTool {
		return tool, name
	}
	return caskDependencyTarget(tool, name)
}

func caskDependencyTarget(tool, name string) (string, string) {
	targetTool, targetName, qualified := strings.Cut(name, "/")
	if !qualified {
		return tool, name
	}
	validTool := targetTool == core.ToolHomebrew || targetTool == homebrewCaskTool
	if !validTool {
		return "", ""
	}
	return targetTool, targetName
}

func filterPackages(packages []*core.PackageInfo, opts packageListOptions) ([]*core.PackageInfo, error) {
	cutoff, err := unusedPackageCutoff(opts.Unused)
	if err != nil {
		return nil, err
	}
	search := strings.ToLower(strings.TrimSpace(opts.Search))
	filtered := helpers.Filter(packages, func(pkg *core.PackageInfo) bool {
		tool := core.NormalizeToolName(opts.Tool)
		wrongTool := tool != "" && pkg.Tool != tool
		if wrongTool {
			return false
		}
		if packageExcludedBySearch(pkg, search) {
			return false
		}
		return !packageUsedAfterCutoff(pkg, cutoff)
	})
	return filtered, nil
}

func unusedPackageCutoff(unused string) (time.Time, error) {
	if unused == "" {
		return time.Time{}, nil
	}
	duration, err := parseDuration(unused)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid unused duration: %w", err)
	}
	return time.Now().Add(-duration), nil
}

func packageExcludedBySearch(pkg *core.PackageInfo, search string) bool {
	if search == "" {
		return false
	}
	return !packageMatchesSearch(pkg, search)
}

func packageUsedAfterCutoff(pkg *core.PackageInfo, cutoff time.Time) bool {
	if cutoff.IsZero() {
		return false
	}
	return !packageUnusedSince(pkg, cutoff)
}

func printPackageList(packages []*core.PackageInfo, format string, dependents map[string][]string) error {
	out := cliOutput()
	switch format {
	case formatJSON:
		return printPackageJSON(out, packages)
	case formatCSV:
		return printPackageCSV(out, packages)
	case formatTable:
		return printPackageTable(out, packages, dependents)
	default:
		return validateOutputFormat(format, formatTable, formatJSON, formatCSV)
	}
}

func printPackageJSON(out *dx.Out, packages []*core.PackageInfo) error {
	if packages == nil {
		packages = []*core.PackageInfo{}
	}
	enc := json.NewEncoder(out.Stdout())
	enc.SetIndent("", "  ")
	return enc.Encode(packages)
}

func printPackageCSV(out *dx.Out, packages []*core.PackageInfo) error {
	writer := csv.NewWriter(out.Stdout())
	if err := writer.Write([]string{"tool", "name", "version", "usage_count", "last_used", "path"}); err != nil {
		return err
	}
	for _, pkg := range packages {
		if err := writer.Write(packageCSVRow(pkg)); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func packageCSVRow(pkg *core.PackageInfo) []string {
	return []string{
		pkg.Tool,
		pkg.Name,
		pkg.Version,
		strconv.Itoa(pkg.UsageCount),
		formatLastUsed(pkg.LastUsed),
		pkg.Path,
	}
}

func printPackageTable(out *dx.Out, packages []*core.PackageInfo, dependents map[string][]string) error {
	if len(packages) == 0 {
		out.Println(out.StyleData(dx.Info, "No packages found"))
		return nil
	}
	writePackageTable(out.Stdout(), packages, 0, dependents)
	return nil
}

func runPackageBrowser(canUninstall bool, directory string) error {
	options := packageListOptions{Directory: directory}
	packages, dependents, err := loadFilteredPackages(options)
	if err != nil {
		return err
	}
	out := cliOutput()
	reader := bufio.NewReader(out.Stdin())
	browser := packageBrowser{
		packages:     packages,
		dependents:   dependents,
		reader:       reader,
		canUninstall: canUninstall,
		directory:    directory,
	}
	return browser.run()
}

const browserFooterRows = 2

type packageBrowser struct {
	packages          []*core.PackageInfo
	directory         string
	dependents        map[string][]string
	reader            *bufio.Reader
	terminal          *browserTerminal
	search            string
	previousSearch    string
	previousSelection int
	isSearching       bool
	selection         int
	detail            *core.PackageInfo
	pendingUninstall  *core.PackageInfo
	pendingLauncher   *bunLauncher
	removalPrompt     string
	notice            string
	canUninstall      bool
}

func (b *packageBrowser) run() (err error) {
	if err := b.start(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, b.close()) }()
	return b.runSteps()
}

func (b *packageBrowser) start() error {
	terminal, err := startBrowserTerminal()
	if err != nil {
		return err
	}
	b.terminal = terminal
	return b.activate()
}

func (b *packageBrowser) activate() error {
	if b.terminal == nil {
		return nil
	}
	b.reader = bufio.NewReader(b.terminal)
	_, err := fmt.Fprint(cliOutput().Stderr(), "\x1b[?1049h")
	if err != nil {
		return errors.Join(err, b.close())
	}
	return nil
}

func (b *packageBrowser) resume() error {
	if err := b.terminal.resume(); err != nil {
		return err
	}
	if err := b.terminal.discardInput(); err != nil {
		return err
	}
	return b.activate()
}

func (b *packageBrowser) close() error {
	if b.terminal == nil {
		return nil
	}
	_, screenErr := fmt.Fprint(cliOutput().Stderr(), "\x1b[?1049l")
	return errors.Join(screenErr, b.terminal.restore())
}

func (b *packageBrowser) runSteps() error {
	for {
		done, err := b.runStep()
		isFinished := errors.Is(err, io.EOF) || errors.Is(err, context.Canceled)
		if isFinished {
			return nil
		}
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

func (b *packageBrowser) runStep() (bool, error) {
	filtered, err := b.filteredPackages()
	if err != nil {
		return false, err
	}
	b.moveSelection(0, len(filtered))
	if err := b.render(filtered); err != nil {
		return false, err
	}
	input, err := readBrowserKey(b.reader)
	if errors.Is(err, errBrowserResize) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return b.handleInput(input, filtered)
}

func (b *packageBrowser) filteredPackages() ([]*core.PackageInfo, error) {
	filtered, err := filterPackages(b.packages, packageListOptions{Search: b.search})
	if err != nil {
		return nil, err
	}
	sortPackages(filtered)
	return filtered, nil
}

func (b *packageBrowser) moveSelection(delta, count int) {
	b.selection = max(0, min(b.selection+delta, count-1))
}

func (b *packageBrowser) pageSize() int {
	rows, _ := b.terminal.dimensions()
	const headingRows = 3
	available := rows - headingRows - browserFooterRows
	if b.directory != "" {
		available--
	}
	hasSearchLine := b.isSearching || b.search != ""
	if hasSearchLine {
		available--
	}
	if b.notice != "" {
		available--
	}
	return max(0, available)
}

func (b *packageBrowser) pageOffset() int {
	size := max(1, b.pageSize())
	page := b.selection / size
	return page * size
}

func (b *packageBrowser) handleInput(input string, filtered []*core.PackageInfo) (bool, error) {
	if input == "quit" {
		return true, nil
	}
	if b.pendingUninstall != nil {
		return false, b.handleConfirmation(input)
	}
	if b.isSearching {
		b.handleSearch(input, filtered)
		return false, nil
	}
	if input == actionUninstall {
		return false, b.promptSelected(filtered)
	}
	b.detail = nil
	done, err := b.handleBrowserKey(input, filtered)
	b.notice = ""
	return done, err
}

func (b *packageBrowser) handleBrowserKey(input string, filtered []*core.PackageInfo) (bool, error) {
	switch input {
	case actionQuit:
		return true, nil
	case "up", "down", "pageup", "pagedown", actionNext, actionPrevious:
		b.navigate(input, len(filtered))
	case actionSearch:
		b.previousSearch, b.previousSelection = b.search, b.selection
		b.search = ""
		b.selection = 0
		b.isSearching = true
	case "enter":
		b.detail = b.selectedPackage(filtered)
	}
	return false, nil
}

func (b *packageBrowser) navigate(key string, count int) {
	switch key {
	case "up":
		b.moveSelection(-1, count)
	case "down":
		b.moveSelection(1, count)
	case "pageup", actionPrevious:
		b.moveSelection(-b.pageSize(), count)
	case "pagedown", actionNext:
		b.moveSelection(b.pageSize(), count)
	}
}

func (b *packageBrowser) handleSearch(key string, filtered []*core.PackageInfo) {
	switch key {
	case "escape":
		b.isSearching = false
		b.search = b.previousSearch
		b.selection = b.previousSelection
	case "enter":
		b.isSearching = false
		b.detail = b.selectedPackage(filtered)
	case "up", "down":
		b.isSearching = false
	default:
		b.editSearch(key)
	}
}

func (b *packageBrowser) editSearch(key string) {
	if key == "backspace" {
		_, width := utf8.DecodeLastRuneInString(b.search)
		b.search = b.search[:len(b.search)-width]
		return
	}
	if utf8.RuneCountInString(key) == 1 {
		b.search += key
	}
}

func (b *packageBrowser) selectedPackage(filtered []*core.PackageInfo) *core.PackageInfo {
	if b.selection >= len(filtered) {
		return nil
	}
	return filtered[b.selection]
}

func (b *packageBrowser) promptSelected(filtered []*core.PackageInfo) error {
	if b.pageSize() == 0 {
		return nil
	}
	b.notice = ""
	return b.openUninstall(b.selectedPackage(filtered))
}

func (b *packageBrowser) openUninstall(pkg *core.PackageInfo) error {
	canPrompt := b.canUninstall && pkg != nil
	if !canPrompt {
		return nil
	}
	if !supportsUninstall(pkg) {
		b.notice = fmt.Sprintf("uninstall is not supported for %s packages", pkg.Tool)
		return nil
	}
	warning, err := b.prepareRemoval(pkg)
	if err != nil {
		b.notice = err.Error()
		return nil
	}
	b.removalPrompt = warning
	b.pendingUninstall = pkg
	return b.terminal.discardInput()
}

func (b *packageBrowser) prepareRemoval(pkg *core.PackageInfo) (string, error) {
	b.pendingLauncher = linkedBunLauncher(pkg)
	if b.pendingLauncher != nil {
		return fmt.Sprintf("Remove %s from PATH?", packageText(pkg.Name)), nil
	}
	return removalWarning(pkg)
}

func (b *packageBrowser) handleConfirmation(key string) error {
	switch key {
	case "y", "Y":
		rows, columns := b.terminal.dimensions()
		if !uninstallDialogFits(b.uninstallDialogLines(columns), rows, columns) {
			return nil
		}
		pkg := b.pendingUninstall
		b.pendingUninstall = nil
		return b.uninstallConfirmed(pkg)
	case "enter", "escape", "n", "N", actionQuit:
		b.pendingUninstall = nil
		b.pendingLauncher = nil
		b.notice = "uninstall cancelled"
	}
	return nil
}

func (b *packageBrowser) uninstallConfirmed(pkg *core.PackageInfo) error {
	if b.pendingLauncher != nil {
		launcher := b.pendingLauncher
		b.pendingLauncher = nil
		return b.removeBunLauncher(pkg, launcher)
	}
	if err := b.close(); err != nil {
		return err
	}
	err := uninstallPackage(pkg, b.removalPrompt)
	if resumeErr := b.resume(); resumeErr != nil {
		return errors.Join(err, resumeErr)
	}
	return b.showRemovalResult(pkg, err)
}

func (b *packageBrowser) removeBunLauncher(pkg *core.PackageInfo, launcher *bunLauncher) error {
	err := removeLinkedBunLauncher(pkg, launcher)
	if err == nil {
		err = removeUninstalledPackageState(pkg)
	}
	return b.finishRemoval(fmt.Sprintf("%s removed from PATH", pkg.Name), err)
}

func (b *packageBrowser) showRemovalResult(pkg *core.PackageInfo, err error) error {
	var changed *removalConfirmation
	if errors.As(err, &changed) {
		b.pendingUninstall = pkg
		b.removalPrompt = changed.warning
		return b.terminal.discardInput()
	}
	return b.finishRemoval(fmt.Sprintf("%s uninstalled", pkg.Name), err)
}

func (b *packageBrowser) finishRemoval(notice string, err error) error {
	b.notice = notice
	if err != nil {
		b.notice = err.Error()
	}
	b.detail = nil
	return b.reloadPackages()
}

func linkedBunLauncher(pkg *core.PackageInfo) *bunLauncher {
	if !isInferredBunCommand(pkg) {
		return nil
	}
	bin, global := bunLinkDirs()
	validDirs := filepath.IsAbs(bin) && filepath.IsAbs(global)
	if !validDirs {
		return nil
	}
	path := filepath.Join(bin, pkg.Name)
	registration := filepath.Join(global, "node_modules", pkg.Name)
	if !pointsIntoBunRegistration(path, registration) {
		return nil
	}
	return inspectBunLauncher(path)
}

func isInferredBunCommand(pkg *core.PackageInfo) bool {
	hasMetadata := pkg.Version != "" || pkg.Path != ""
	isInferred := pkg.Tool == core.ToolBun && !hasMetadata
	if !isInferred {
		return false
	}
	validName := validatePackageManagerName(pkg.Name) == nil
	isCommand := filepath.Base(pkg.Name) == pkg.Name
	return validName && isCommand
}

func inspectBunLauncher(path string) *bunLauncher {
	info, err := safefs.Lstat(path)
	if err != nil {
		return nil
	}
	isSymlink := info.Mode()&os.ModeSymlink != 0
	if !isSymlink {
		return nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	return &bunLauncher{path: path, target: target, info: info}
}

func bunLinkDirs() (bin, global string) {
	defaultBin := bunGlobalBinDir()
	bin = os.Getenv("BUN_INSTALL_BIN")
	if bin == "" {
		bin = defaultBin
	}
	global = os.Getenv("BUN_INSTALL_GLOBAL_DIR")
	useDefault := global == "" && defaultBin != ""
	if useDefault {
		global = filepath.Join(filepath.Dir(defaultBin), "install", "global")
	}
	return bin, global
}

func pointsIntoBunRegistration(path, registration string) bool {
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	relative, err := filepath.Rel(registration, target)
	isInside := relative != "." && filepath.IsLocal(relative)
	isRegistrationTarget := err == nil && isInside
	if !isRegistrationTarget {
		return false
	}
	_, err = os.Readlink(registration)
	return err == nil
}

func removeLinkedBunLauncher(pkg *core.PackageInfo, launcher *bunLauncher) error {
	current := linkedBunLauncher(pkg)
	if !launcher.matches(current) {
		return changedInstallation(pkg)
	}
	root, err := os.OpenRoot(filepath.Dir(launcher.path))
	if err != nil {
		return fmt.Errorf("open Bun bin directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(pkg.Name)
	matches := err == nil && os.SameFile(launcher.info, info)
	if !matches {
		return changedInstallation(pkg)
	}
	if err := root.Remove(pkg.Name); err != nil {
		return fmt.Errorf("remove Bun launcher %s: %w", launcher.path, err)
	}
	return nil
}

func (launcher *bunLauncher) matches(current *bunLauncher) bool {
	if current == nil {
		return false
	}
	samePath := current.path == launcher.path
	sameTarget := current.target == launcher.target
	return samePath && sameTarget
}

func (e *removalConfirmation) Error() string {
	message := strings.TrimSuffix(e.warning, " Remove it anyway?")
	return message + " Open diu manage to decide."
}

func (b *packageBrowser) reloadPackages() error {
	options := packageListOptions{Directory: b.directory}
	packages, dependents, err := loadFilteredPackages(options)
	if err != nil {
		return err
	}
	b.packages = packages
	b.dependents = dependents
	return nil
}

func (b *packageBrowser) render(filtered []*core.PackageInfo) error {
	if b.terminal != nil {
		if _, err := fmt.Fprint(cliOutput().Stderr(), "\x1b[H\x1b[2J"); err != nil {
			return err
		}
	}
	b.printScreen(filtered)
	if b.pendingUninstall != nil {
		b.printUninstallDialog()
	}
	return nil
}

func (b *packageBrowser) printScreen(packages []*core.PackageInfo) {
	out := cliOutput()
	_, columns := b.terminal.dimensions()
	if b.pageSize() == 0 {
		out.UI(dx.Truncate("Resize terminal", columns))
		b.printFooter(out)
		return
	}
	if b.detail != nil {
		b.printPackageDetail(out, columns)
	} else {
		b.printList(out, packages, columns)
	}
	if b.notice != "" {
		out.UILine(dx.Truncate(packageText(b.notice), columns))
	}
	b.printFooter(out)
}

func (b *packageBrowser) printList(out *dx.Out, packages []*core.PackageInfo, columns int) {
	out.UILine()
	title := "DIU Packages · All directories"
	if b.directory != "" {
		title = "DIU Packages"
	}
	out.UILine(out.UIStyle(dx.Highlight, dx.Truncate(title, columns)))
	b.printDirectory(out, columns)
	showAppliedSearch := b.search != "" && !b.isSearching
	if showAppliedSearch {
		label := out.UIStyle(dx.Muted, "Search:") + " " + b.search
		out.UILine(dx.Truncate(label, columns))
	}
	b.printPackages(out, packages, columns)
	if b.isSearching {
		out.UILine(dx.Truncate("/ "+b.search, columns))
	}
}

func (b *packageBrowser) printDirectory(out *dx.Out, columns int) {
	if b.directory == "" {
		return
	}
	label := out.UIStyle(dx.Muted, "Directory:") + " " + packageText(b.directory)
	out.UILine(dx.Truncate(label, columns))
}

func (b *packageBrowser) printPackages(out *dx.Out, packages []*core.PackageInfo, columns int) {
	const margin = " "
	tableWidth := max(0, columns-2*len(margin))
	if len(packages) == 0 {
		out.UILine(margin + out.UIStyle(dx.Info, dx.Truncate("No packages found", tableWidth)))
		return
	}
	offset := b.pageOffset()
	end := min(offset+b.pageSize(), len(packages))
	page := packages[offset:end]
	widths := packageColumnWidths(page, offset, b.dependents, tableWidth, tableWidth)
	header := dx.Truncate(packageHeader(widths), tableWidth)
	out.UILine(margin + out.UIStyle(dx.Muted, header))
	for index, pkg := range page {
		row := b.packageRow(out.Stderr(), pkg, offset+index, widths, tableWidth)
		out.UILine(margin + row)
	}
}

func (b *packageBrowser) packageRow(writer io.Writer, pkg *core.PackageInfo, index int, widths []int, tableWidth int) string {
	required := b.dependents[pkg.Tool+"/"+pkg.Name]
	values := packageRowValues(pkg, index+1, required)
	values[0] = ""
	selected := index == b.selection
	if selected {
		values[0] = ">"
	}
	values[packageDescriptionColumn] = packageDescription(pkg, widths[packageDescriptionColumn], writer)
	styled := styledPackageRow(writer, widths, values, pkg.UsageCount)
	row := dx.Truncate(styled, tableWidth)
	if selected {
		return dx.SelectedRow(writer, dx.PadRight(row, tableWidth))
	}
	return row
}

func (b *packageBrowser) printFooter(out *dx.Out) {
	first, last := b.footerLines(out)
	if b.terminal == nil {
		out.UILine(first)
		out.UILine(last)
		return
	}
	rows, columns := b.terminal.dimensions()
	out.UIPrintf("\x1b[%d;1H\x1b[2K%s", max(1, rows-1), dx.Truncate(first, columns))
	out.UIPrintf("\x1b[%d;1H\x1b[2K%s", rows, dx.Truncate(last, columns))
}

func (b *packageBrowser) footerLines(out *dx.Out) (string, string) {
	if b.pendingUninstall != nil {
		return "", ""
	}
	uninstall := ""
	if b.canUninstall {
		uninstall = browserAction(out, "u", "uninstall", dx.Warning) + "  "
	}
	if b.isSearching {
		hint := "↓ focus results"
		if b.canUninstall {
			hint += "  then " + strings.TrimSpace(uninstall)
		}
		return "Enter details  Esc cancel", hint
	}
	if b.detail != nil {
		return "Esc back", uninstall + "q quit"
	}
	return listFooterLines(out, uninstall)
}

func listFooterLines(out *dx.Out, uninstall string) (string, string) {
	navigation := []string{
		browserAction(out, "↑/↓", "select", dx.Accent),
		browserAction(out, "PgUp/PgDn", "page", dx.Accent),
		browserAction(out, "Enter", "details", dx.Accent),
	}
	search := browserAction(out, "/", "search", dx.Accent)
	quit := browserAction(out, "q", "quit", dx.Accent)
	actions := uninstall + search + "  " + quit
	return strings.Join(navigation, "  "), actions
}

func browserAction(out *dx.Out, key, label string, tone dx.Tone) string {
	keyText := out.UIStyle(tone, key)
	labelText := out.UIStyle(dx.Muted, label)
	return fmt.Sprintf("%s %s", keyText, labelText)
}

func (b *packageBrowser) printUninstallDialog() {
	rows, columns := b.terminal.dimensions()
	lines := b.uninstallDialogLines(columns)
	if !uninstallDialogFits(lines, rows, columns) {
		lines = []string{dx.Truncate("Resize or Esc", columns)}
	}
	b.drawDialog(lines, rows, columns)
}

func uninstallDialogFits(lines []string, rows, columns int) bool {
	fits := len(lines) <= rows && columns >= 18
	return fits
}

func (b *packageBrowser) uninstallDialogLines(columns int) []string {
	question := b.removalPrompt
	pkg := b.pendingUninstall
	if packageInstallScope(pkg) == "Global" {
		question = globalUninstallQuestion(pkg, question)
	} else if question == "" {
		question = fmt.Sprintf("Uninstall %s?", packageText(pkg.Name))
	}
	return uninstallDialogLines(question, columns)
}

func globalUninstallQuestion(pkg *core.PackageInfo, warning string) string {
	question := fmt.Sprintf("Uninstall global %s (%s)?", packageText(pkg.Name), pkg.Tool)
	if warning == "" {
		return question
	}
	warningText := strings.TrimSuffix(warning, " Remove it anyway?")
	return fmt.Sprintf("%s\n%s", question, warningText)
}

func (b *packageBrowser) drawDialog(lines []string, rows, columns int) {
	row := 1 + (rows-len(lines))/2
	column := 1 + (columns-dx.VisibleWidth(lines[0]))/2
	for index, line := range lines {
		if b.terminal == nil {
			cliOutput().UILine(line)
		} else {
			cliOutput().UIPrintf("\x1b[%d;%dH%s", row+index, column, line)
		}
	}
}

func uninstallDialogLines(question string, columns int) []string {
	paragraphs := strings.Split(question, "\n")
	width := 14
	for _, paragraph := range paragraphs {
		width = max(width, dx.VisibleWidth(paragraph))
	}
	width = max(1, min(columns-4, width))
	border := "+" + strings.Repeat("-", width+2) + "+"
	lines := []string{border}
	for _, line := range wrapPackageDescription(question, width) {
		lines = append(lines, "| "+dx.PadRight(line, width)+" |")
	}
	choiceRow := "| " + dx.PadRight("[y/N]", width) + " |"
	return append(lines, choiceRow, border)
}

func wrapDialogText(text string, width int) []string {
	var lines []string
	var line strings.Builder
	cells := 0
	for _, r := range text {
		size := dx.VisibleWidth(string(r))
		needsWrap := cells > 0 && cells+size > width
		if needsWrap {
			lines = append(lines, line.String())
			line.Reset()
			cells = 0
		}
		line.WriteRune(r)
		cells += size
	}
	return append(lines, line.String())
}

func writePackageTable(writer io.Writer, packages []*core.PackageInfo, offset int, dependents map[string][]string) {
	widths := packageColumnWidths(packages, offset, dependents, reportColumns, reportDescriptionWidth)
	_, _ = fmt.Fprintln(writer, dx.Paint(writer, dx.Muted, packageHeader(widths)))
	for _, row := range packageRows(packages, offset, dependents, writer) {
		_, _ = fmt.Fprintln(writer, row)
	}
}

func packageHeader(widths []int) string {
	usesHeader := fmt.Sprintf("%*s", widths[packageUsesColumn], packageUsesHeading)
	return dx.Row(widths, "", "package", "scope", usesHeader, "last seen", "required by", "description")
}

func packageRows(packages []*core.PackageInfo, offset int, dependents map[string][]string, writer io.Writer) []string {
	rows := make([]string, 0, len(packages))
	widths := packageColumnWidths(packages, offset, dependents, reportColumns, reportDescriptionWidth)
	for index, pkg := range packages {
		required := dependents[pkg.Tool+"/"+pkg.Name]
		values := packageRowValues(pkg, offset+index+1, required)
		values[packageDescriptionColumn] = packageDescription(pkg, widths[packageDescriptionColumn], writer)
		row := styledPackageRow(writer, widths, values, pkg.UsageCount)
		rows = append(rows, row)
	}
	return rows
}

func packageColumnWidths(packages []*core.PackageInfo, offset int, dependents map[string][]string, columns, descriptionLimit int) []int {
	lastSelection := strconv.Itoa(offset + len(packages))
	usesWidth := len(packageUsesHeading)
	widths := []int{max(3, len(lastSelection)), 7, packageScopeWidth, usesWidth, 10, 11, 11}
	extra := max(0, columns-reportColumns)
	nameLimit := 18 + extra/4
	dependentsLimit := 16 + extra/5
	limits := []int{widths[0], nameLimit, packageScopeWidth, 20, 10, dependentsLimit, descriptionLimit}
	for index, pkg := range packages {
		required := dependents[pkg.Tool+"/"+pkg.Name]
		values := packageRowValues(pkg, offset+index+1, required)
		growPackageWidths(widths, limits, values)
	}
	return fitPackageWidths(widths, columns)
}

func growPackageWidths(widths, limits []int, values []string) {
	for column, value := range values {
		width := min(limits[column], dx.VisibleWidth(value))
		widths[column] = max(widths[column], width)
	}
}

func fitPackageWidths(widths []int, columns int) []int {
	total := (len(widths) - 1) * 2
	for _, width := range widths {
		total += width
	}
	excess := max(0, total-columns)
	descriptionTarget := max(minimumDescriptionWidth, columns/3)
	descriptionMinimum := min(widths[packageDescriptionColumn], descriptionTarget)
	minimums := []int{3, 7, packageScopeWidth, len(packageUsesHeading), 10, 11, descriptionMinimum}
	for _, column := range []int{packageDescriptionColumn, packageRequiredByColumn, packageNameColumn} {
		available := widths[column] - minimums[column]
		shrink := min(excess, available)
		widths[column] -= shrink
		excess -= shrink
	}
	descriptionFloor := min(widths[packageDescriptionColumn], minimumDescriptionWidth)
	descriptionSlack := widths[packageDescriptionColumn] - descriptionFloor
	widths[packageDescriptionColumn] -= min(excess, descriptionSlack)
	return widths
}

func packageRowValues(pkg *core.PackageInfo, selection int, required []string) []string {
	name := packageRowName(pkg)
	scope := packageText(packageInstallScope(pkg))
	uses := strconv.Itoa(pkg.UsageCount)
	last := lastSeen(pkg.LastUsed)
	requiredBy := packageNames(required)
	description := packageText(pkg.Description)
	if dx.HTTPURL(pkg.Homepage) != "" {
		description += " " + packageProjectMarker
	}
	return []string{strconv.Itoa(selection), name, scope, uses, last, requiredBy, description}
}

func packageRowName(pkg *core.PackageInfo) string {
	name := packageDisplayName(pkg)
	hasExecutablePath := pkg.Tool == core.ToolExecutable && pkg.Path != ""
	if !hasExecutablePath {
		return name
	}
	location := executableRowLocation(pkg.Path)
	return fmt.Sprintf("%s %s", name, location)
}

func executableRowLocation(path string) string {
	directory := filepath.Dir(path)
	slashDirectory := filepath.ToSlash(directory) + "/"
	project, _, inNodeModules := strings.Cut(slashDirectory, "/node_modules/")
	hasProject := inNodeModules && project != ""
	if hasProject {
		return packageText(filepath.Base(project))
	}
	if filepath.Base(directory) == "bin" {
		directory = filepath.Dir(directory)
	}
	return packageText(displayLocalPath(directory))
}

func styledPackageRow(writer io.Writer, widths []int, values []string, usageCount int) string {
	usageTone := packageUsageTone(usageCount)
	tones := []dx.Tone{dx.Muted, dx.Accent, dx.Muted, usageTone, dx.Muted, dx.Highlight, dx.White}
	cells := make([]string, len(values))
	for column, value := range values {
		value = dx.Truncate(value, widths[column])
		if column == packageUsesColumn {
			value = fmt.Sprintf("%*s", widths[column], value)
		} else {
			value = dx.PadRight(value, widths[column])
		}
		cells[column] = dx.Paint(writer, tones[column], value)
	}
	return strings.TrimRight(strings.Join(cells, "  "), " ")
}

func packageUsageTone(uses int) dx.Tone {
	if uses <= 0 {
		return dx.Muted
	}
	if uses < 100 {
		return dx.Warning
	}
	return dx.Success
}

func packageDescription(pkg *core.PackageInfo, width int, writer io.Writer) string {
	description := packageText(pkg.Description)
	homepage := dx.HTTPURL(pkg.Homepage)
	if homepage == "" {
		return dx.Truncate(description, width)
	}
	markerWidth := dx.VisibleWidth(packageProjectMarker) + 1
	description = dx.Truncate(description, width-markerWidth)
	marker := dx.Hyperlink(writer, packageProjectMarker, homepage)
	return fmt.Sprintf("%s %s", description, marker)
}

func packageDisplayName(pkg *core.PackageInfo) string {
	hasExecutablePath := pkg.Tool == core.ToolExecutable && pkg.Path != ""
	if hasExecutablePath {
		return packageText(filepath.Base(pkg.Path))
	}
	return packageText(pkg.Name)
}

func (b *packageBrowser) printPackageDetail(out *dx.Out, columns int) {
	pkg := b.detail
	users := b.dependents[pkg.Tool+"/"+pkg.Name]
	lines := packageDetailLines(out, pkg, users)
	available := b.detailHeight()
	if len(lines) > available {
		out.UILine(dx.Truncate("Resize terminal to see package details", columns))
		return
	}
	description := packageDescriptionLines(out, pkg.Description, columns, available-len(lines))
	lines = append(lines, description...)
	if len(lines) < available {
		out.UILine()
	}
	for _, line := range lines {
		out.UILine(dx.Truncate(line, columns))
	}
}

func (b *packageBrowser) detailHeight() int {
	rows, _ := b.terminal.dimensions()
	if b.notice != "" {
		rows--
	}
	return rows - browserFooterRows
}

func packageDetailLines(out *dx.Out, pkg *core.PackageInfo, users []string) []string {
	uses := strconv.Itoa(pkg.UsageCount)
	seen := lastSeen(pkg.LastUsed)
	lines := []string{
		out.UIStyle(dx.Accent, packageDisplayName(pkg)),
		packageDetailField(out, "Tool:", pkg.Tool),
		packageDetailField(out, "Recorded uses:", uses),
		packageDetailField(out, "Last seen:", seen),
		packageDetailField(out, "Required by:", dependentText(users)),
		packageDetailField(out, "Depends on:", requirementText(pkg.Dependencies)),
	}
	lines = appendPackageDetailField(lines, out, "Project:", dx.HTTPURL(pkg.Homepage))
	lines = appendPackageDetailField(lines, out, "Version:", pkg.Version)
	scope := packageInstallScope(pkg)
	lines = appendPackageDetailField(lines, out, "Install scope:", scope)
	return appendPackageDetailField(lines, out, "Path:", pkg.Path)
}

func packageDescriptionLines(out *dx.Out, text string, columns, available int) []string {
	text = strings.TrimSpace(text)
	canShowDescription := text != "" && available > 0
	if !canShowDescription {
		return nil
	}
	const label = "Description:"
	indent := strings.Repeat(" ", len(label)+1)
	width := max(1, columns-len(indent))
	lines := wrapPackageDescription(text, width)
	if len(lines) > available {
		lines = lines[:available]
		lines[available-1] = dx.Truncate(lines[available-1]+"…", width)
	}
	for index := 1; index < len(lines); index++ {
		lines[index] = indent + lines[index]
	}
	lines[0] = out.UIStyle(dx.Muted, label) + " " + lines[0]
	return lines
}

func wrapPackageDescription(text string, width int) []string {
	var lines []string
	for paragraph := range strings.SplitSeq(text, "\n") {
		clean := packageText(paragraph)
		if strings.TrimSpace(paragraph) == "" {
			clean = ""
		}
		wrapped := wrapDescriptionLine(clean, width)
		lines = append(lines, wrapped...)
	}
	return lines
}

func wrapDescriptionLine(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		next := strings.TrimSpace(line + " " + word)
		if dx.VisibleWidth(next) <= width {
			line = next
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
		chunks := wrapDialogText(word, width)
		last := len(chunks) - 1
		lines = append(lines, chunks[:last]...)
		line = chunks[last]
	}
	return append(lines, line)
}

func packageInstallScope(pkg *core.PackageInfo) string {
	hasInstallMetadata := pkg.Version != "" && pkg.Path != ""
	isGlobalNodeInstall := nodeManager(pkg.Tool) && hasInstallMetadata
	if isGlobalNodeInstall {
		return "Global"
	}
	return ""
}

func appendPackageDetailField(lines []string, out *dx.Out, label, value string) []string {
	if value == "" {
		return lines
	}
	return append(lines, packageDetailField(out, label, value))
}

func packageDetailField(out *dx.Out, label, value string) string {
	styledLabel := out.UIStyle(dx.Muted, label)
	line := styledLabel + " " + packageText(value)
	return line
}

func dependentText(users []string) string {
	if len(users) == 0 {
		return "No known dependents"
	}
	return packageNames(users)
}

func requirementText(names []string) string {
	if names == nil {
		return "Unknown"
	}
	if len(names) == 0 {
		return "None reported"
	}
	return packageNames(names)
}

func uninstallByName(name, tool string, shouldAssumeYes bool, shouldDryRun bool) error {
	if err := validateNamedUninstall(shouldAssumeYes, shouldDryRun); err != nil {
		return err
	}

	pkg, err := findNamedPackage(name, tool)
	if err != nil {
		return err
	}
	if shouldDryRun {
		if err := confirmRemoval(pkg, ""); err != nil {
			return err
		}
		return printDryRunUninstall(pkg)
	}

	return uninstallPackage(pkg, "")
}

func validateNamedUninstall(shouldAssumeYes bool, shouldDryRun bool) error {
	canSkipPrompt := shouldAssumeYes || shouldDryRun
	if canSkipPrompt {
		return nil
	}
	return fmt.Errorf("--yes is required when bypassing interactive uninstall")
}

func findNamedPackage(name, tool string) (*core.PackageInfo, error) {
	packages, _, err := loadFilteredPackages(packageListOptions{
		Tool:   tool,
		Search: name,
		Limit:  0,
	})
	if err != nil {
		return nil, err
	}
	return singlePackageMatch(packages, name)
}

func singlePackageMatch(packages []*core.PackageInfo, name string) (*core.PackageInfo, error) {
	matches := exactPackageMatches(packages, name)
	if len(matches) == 0 {
		return nil, fmt.Errorf("package not found: %s", name)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("multiple packages match %s; pass --tool", name)
	}
	return matches[0], nil
}

func printDryRunUninstall(pkg *core.PackageInfo) error {
	plan, err := uninstallPlan(pkg)
	if err != nil {
		return err
	}
	arguments := helpers.Map(printableUninstallPlan(pkg, plan), quoteUninstallArgument)
	cliOutput().Println(strings.Join(arguments, " "))
	return nil
}

func quoteUninstallArgument(argument string) string {
	isPlain := argument != "" && strings.IndexFunc(argument, unsafeShellCharacter) < 0
	if isPlain {
		return argument
	}
	return zshSingleQuote(argument)
}

func unsafeShellCharacter(char rune) bool {
	isPlain := packageNameAlphaNumeric(char) || strings.ContainsRune("_./:@=+-", char)
	return !isPlain
}

func exactPackageMatches(packages []*core.PackageInfo, name string) []*core.PackageInfo {
	normalized := strings.ToLower(strings.TrimSpace(name))
	var matches []*core.PackageInfo
	for _, pkg := range packages {
		if strings.ToLower(pkg.Name) == normalized {
			matches = append(matches, pkg)
		}
	}
	return matches
}

func uninstallPackage(pkg *core.PackageInfo, approvedWarning string) error {
	if err := confirmRemoval(pkg, approvedWarning); err != nil {
		return err
	}
	if err := runUninstall(pkg); err != nil {
		return err
	}

	if err := removeUninstalledPackageState(pkg); err != nil {
		return err
	}

	cliOutput().Status(dx.Success, pkg.Name+" uninstalled")
	return nil
}

func confirmRemoval(pkg *core.PackageInfo, approvedWarning string) error {
	warning, err := removalWarning(pkg)
	if err != nil {
		return err
	}
	needsConfirmation := warning != "" && warning != approvedWarning
	if needsConfirmation {
		return &removalConfirmation{warning: warning}
	}
	return nil
}

func removalWarning(pkg *core.PackageInfo) (string, error) {
	users, complete, err := checkRemoval(pkg)
	if err != nil {
		return "", err
	}
	if len(users) > 0 {
		return "", blockedRemoval(pkg, users)
	}
	var possible []string
	if pkg.Tool == core.ToolHomebrew {
		output, err := runCommandOutput("brew", "uses", "--installed", "--skip-recommended", pkg.Name)
		possible = strings.Fields(string(output))
		complete = complete && err == nil && len(possible) == 0
	}
	if complete {
		return "", nil
	}
	return incompleteWarning(pkg, possible)
}

func incompleteWarning(pkg *core.PackageInfo, possible []string) (string, error) {
	_, stored, err := loadFilteredPackages(packageListOptions{})
	if err != nil {
		return "", err
	}
	possible = append(possible, stored[pkg.Tool+"/"+pkg.Name]...)
	slices.Sort(possible)
	warning := fmt.Sprintf("Couldn’t check what needs %s. Remove it anyway?", packageText(pkg.Name))
	if len(possible) > 0 {
		warning = "Possible dependents — " + packageNames(slices.Compact(possible)) + ". " + warning
	}
	return warning, nil
}

func checkRemoval(pkg *core.PackageInfo) ([]string, bool, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, false, err
	}
	if _, err := uninstallPlan(pkg); err != nil {
		return nil, false, err
	}
	return currentUsers(pkg)
}

func currentUsers(pkg *core.PackageInfo) ([]string, bool, error) {
	switch pkg.Tool {
	case core.ToolGo, core.ToolGoBinary:
		if err := verifyGoBinary(pkg); err != nil {
			return nil, false, changedInstallation(pkg)
		}
	case core.ToolGem:
		return monitors.RubyGemsUsers(pkg)
	case core.ToolNPM, core.ToolPNPM, core.ToolBun, core.ToolUV, core.ToolPip:
		return checkInstalledUsers(pkg, pkg.Tool)
	case core.ToolHomebrew, homebrewCaskTool:
		return checkInstalledUsers(pkg, core.ToolHomebrew)
	}
	return nil, false, nil
}

func checkInstalledUsers(pkg *core.PackageInfo, tool string) ([]string, bool, error) {
	config, err := core.LoadConfig("")
	if err != nil {
		return nil, false, err
	}
	packages, scanErr := currentPackages(config, tool)
	if !matchingInstall(pkg, packages) {
		return nil, false, changedInstallation(pkg)
	}
	noLookup := nodeManager(tool) || tool == core.ToolUV
	if noLookup {
		return nil, false, nil
	}
	return verifiedUsers(pkg, packages, config, scanErr)
}

func currentPackages(config *core.Config, tool string) ([]*core.PackageInfo, error) {
	if tool == core.ToolHomebrew {
		config.Tools.Homebrew.ShouldTrackCasks = true
		return monitors.HomebrewRemovalInventory(config)
	}
	monitor, err := monitors.NewMonitor(tool)
	if err != nil {
		return nil, err
	}
	if err := monitor.Initialize(config); err != nil {
		return nil, err
	}
	return monitor.GetInstalledPackages()
}

func verifiedUsers(pkg *core.PackageInfo, packages []*core.PackageInfo, config *core.Config, scanErr error) ([]string, bool, error) {
	users := packageDependents(packages)[pkg.Tool+"/"+pkg.Name]
	complete := scanErr == nil && allRequirementsKnown(packages)
	if pkg.Tool != core.ToolHomebrew {
		return users, complete, nil
	}
	launchers, checked := interpreterUsers(config, pkg, packages)
	users = append(users, launchers...)
	slices.Sort(users)
	return slices.Compact(users), complete && checked, nil
}

func changedInstallation(pkg *core.PackageInfo) error {
	name := packageText(pkg.Name)
	message := fmt.Sprintf("The %s installation changed. Run diu scan again.", name)
	return errors.New(message)
}

func matchingInstall(pkg *core.PackageInfo, packages []*core.PackageInfo) bool {
	found := false
	for _, candidate := range packages {
		same := candidate.Name == pkg.Name && candidate.Tool == pkg.Tool
		if !same {
			continue
		}
		invalid := found || !sameInstall(pkg, candidate)
		if invalid {
			return false
		}
		found = true
	}
	return found
}

func allRequirementsKnown(packages []*core.PackageInfo) bool {
	for _, pkg := range packages {
		if pkg.Dependencies == nil {
			return false
		}
	}
	return true
}

func interpreterUsers(config *core.Config, pkg *core.PackageInfo, packages []*core.PackageInfo) ([]string, bool) {
	targets, complete := discoverExecutableTargets(config)
	owners, verified := runtimeProviders(targets, packages, pkg.Name)
	var users []string
	for _, target := range targets {
		self := target.Package == pkg.Name && target.Tool == pkg.Tool
		if self {
			continue
		}
		owner := runtimeOwner(target, owners)
		if owner == pkg.Tool+"/"+pkg.Name {
			users = append(users, target.Package)
		}
		unresolved := owner == "" && needsRuntimeOwner(target.Tool, pkg.Name)
		if unresolved {
			complete = false
		}
	}
	return users, complete && verified
}

func needsRuntimeOwner(tool, formula string) bool {
	if nodeManager(tool) {
		return true
	}
	isRuby := formula == "ruby" || strings.HasPrefix(formula, "ruby@")
	needsOwner := tool == core.ToolGem && isRuby
	return needsOwner
}

func nodeManager(tool string) bool {
	npm := tool == core.ToolNPM || tool == core.ToolPNPM
	isNode := npm || tool == core.ToolBun
	return isNode
}

func runtimeProviders(targets []executableTarget, packages []*core.PackageInfo, selected string) ([]*core.PackageInfo, bool) {
	formulas := installedFormulae(packages)
	complete := true
	var owners []*core.PackageInfo
	for _, target := range targets {
		formula := formulas[target.Package]
		installed := target.Tool == core.ToolHomebrew && formula != nil
		if !installed {
			continue
		}
		if ownedByFormula(target, formula) {
			owners = append(owners, packageFromExecutable(target))
		} else if target.Package == selected {
			complete = false
		}
	}
	return owners, complete
}

func installedFormulae(packages []*core.PackageInfo) map[string]*core.PackageInfo {
	formulas := make(map[string]*core.PackageInfo)
	for _, item := range packages {
		if item.Tool == core.ToolHomebrew {
			formulas[item.Name] = item
		}
	}
	return formulas
}

func ownedByFormula(target executableTarget, pkg *core.PackageInfo) bool {
	if pkg.Path == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(target.OriginalPath)
	if err != nil {
		return false
	}
	root := filepath.Join(pkg.Path, pkg.Version)
	relative, err := filepath.Rel(root, resolved)
	if err != nil {
		return false
	}
	return filepath.IsLocal(relative)
}

func sameInstall(pkg, current *core.PackageInfo) bool {
	match := pkg.Version != "" && pkg.Version == current.Version
	if !match {
		return false
	}
	matches := pkg.Path != "" && pkg.Path == current.Path
	return matches
}

func blockedRemoval(pkg *core.PackageInfo, users []string) error {
	verb := "needs"
	if len(users) > 1 {
		verb = "need"
	}
	message := fmt.Sprintf("Can’t remove %s. %s %s it.", packageText(pkg.Name), packageNames(users), verb)
	return errors.New(message)
}

func packageNames(names []string) string {
	return packageText(strings.Join(names, ", "))
}

func packageText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "—"
	}
	return text
}

func runUninstall(pkg *core.PackageInfo) error {
	plan, err := uninstallPlan(pkg)
	if err != nil {
		return err
	}

	if removesGoBinary(plan) {
		return removeGoBinary(pkg)
	}
	return runCommand(plan[0], plan[1:]...)
}

func removesGoBinary(plan []string) bool {
	if len(plan) != 1 {
		return false
	}
	return plan[0] == removeFilePlan
}

func removeUninstalledPackageState(pkg *core.PackageInfo) error {
	config, err := core.LoadConfig("")
	if err != nil {
		return nil
	}
	return deleteUninstalledPackage(config, pkg)
}

func deleteUninstalledPackage(config *core.Config, pkg *core.PackageInfo) error {
	store, err := storage.NewJSONStorage(config)
	if err != nil {
		return nil
	}
	deleteErr := store.DeletePackage(pkg.Tool, pkg.Name)
	closeErr := store.Close()
	if deleteErr != nil {
		return deletePackageStateError(deleteErr, closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close storage: %w", closeErr)
	}
	return nil
}

func deletePackageStateError(deleteErr error, closeErr error) error {
	if closeErr != nil {
		return fmt.Errorf("failed to delete package state: %w; additionally failed to close storage: %v", deleteErr, closeErr)
	}
	return fmt.Errorf("failed to delete package state: %w", deleteErr)
}

const (
	defaultListLimit             = 20
	reportColumns                = 80
	reportDescriptionWidth       = 36
	minimumDescriptionWidth      = 16
	packageUsesHeading           = "recorded"
	packageScopeWidth            = len("Global")
	packageNameColumn            = 1
	packageUsesColumn            = 3
	packageRequiredByColumn      = 5
	packageDescriptionColumn     = 6
	homebrewCommandName          = "brew"
	noAutoremove                 = "HOMEBREW_NO_AUTOREMOVE=1"
	npmCommandName               = "npm"
	pnpmCommandName              = "pnpm"
	bunCommandName               = "bun"
	pipCommandName               = "pip"
	pip3CommandName              = "pip3"
	uvCommandName                = "uv"
	homebrewCaskTool             = core.ToolHomebrewCask
	homebrewCaskFlag             = "--cask"
	npmGlobalFlag                = "-g"
	pipYesFlag                   = "-y"
	uninstallSubcommand          = "uninstall"
	removeSubcommand             = "remove"
	actionQuit                   = "q"
	actionNext                   = "n"
	actionPrevious               = "p"
	actionSearch                 = "/"
	actionUninstall              = "u"
	removeFilePlan               = "remove-file"
	packageNameAllowedCharacters = "@._+-/"
	packageProjectMarker         = "↗ "
)

func formatLastUsed(lastUsed time.Time) string {
	if lastUsed.IsZero() {
		return "never"
	}
	return lastUsed.Format("2006-01-02")
}

func lastSeen(lastUsed time.Time) string {
	if lastUsed.IsZero() {
		return "No record"
	}
	return formatLastUsed(lastUsed)
}

func validatePackageManagerName(name string) error {
	if err := validatePackageNameShape(name); err != nil {
		return err
	}
	return validatePackageNameCharacters(name)
}

func validatePackageNameShape(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("package name cannot be empty")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("package name cannot contain leading or trailing whitespace")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("package name cannot start with a flag prefix: %s", name)
	}
	absoluteOrIncomplete := strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/")
	if absoluteOrIncomplete {
		return fmt.Errorf("package name cannot be an absolute or incomplete path: %s", name)
	}
	unsafePath := strings.Contains(name, "..") || strings.Contains(name, "//")
	if unsafePath {
		return fmt.Errorf("package name contains an unsafe path segment: %s", name)
	}
	return nil
}

func validatePackageNameCharacters(name string) error {
	hasAlnum := false
	for _, char := range name {
		if packageNameAlphaNumeric(char) {
			hasAlnum = true
			continue
		}
		if strings.ContainsRune(packageNameAllowedCharacters, char) {
			continue
		}
		return fmt.Errorf("package name contains unsupported character %q", char)
	}
	if !hasAlnum {
		return fmt.Errorf("package name must contain a letter or number")
	}
	return nil
}

func packageNameAlphaNumeric(char rune) bool {
	isLower := char >= 'a' && char <= 'z'
	isUpper := char >= 'A' && char <= 'Z'
	isDigit := char >= '0' && char <= '9'
	isAlnum := isLower || isUpper || isDigit
	return isAlnum
}

func removeGoBinary(pkg *core.PackageInfo) error {
	if err := verifyGoBinary(pkg); err != nil {
		return err
	}
	return removeGoBinaryPath(filepath.Clean(pkg.Path))
}

func verifyGoBinary(pkg *core.PackageInfo) error {
	binaryPath, err := validateRemovableExecutablePath(pkg.Path)
	if err != nil {
		return err
	}
	if pkg.Fingerprint == "" {
		return fmt.Errorf("go binary %s has no scan fingerprint; run diu scan before uninstalling", pkg.Name)
	}
	currentFingerprint, err := safefs.SHA256(binaryPath)
	if err != nil {
		return fmt.Errorf("failed to fingerprint %s: %w", binaryPath, err)
	}
	if currentFingerprint != pkg.Fingerprint {
		return fmt.Errorf("go binary %s changed since the last scan; refusing to remove %s", pkg.Name, binaryPath)
	}
	return nil
}

func validateRemovableExecutablePath(path string) (string, error) {
	if err := rejectEmptyExecutablePath(path); err != nil {
		return "", err
	}
	if err := rejectParentPathSegments(path); err != nil {
		return "", err
	}
	cleanPath, err := cleanAbsoluteExecutablePath(path)
	if err != nil {
		return "", err
	}
	if err := validateRemovableExecutableFile(cleanPath); err != nil {
		return "", err
	}
	return cleanPath, nil
}

func validateRemovableExecutableFile(cleanPath string) error {
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("failed to inspect executable %s: %w", cleanPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to remove directory: %s", cleanPath)
	}
	if info.Mode()&core.ExecutableModeMask == 0 {
		return fmt.Errorf("refusing to remove non-executable file: %s", cleanPath)
	}
	return nil
}

func supportsUninstall(pkg *core.PackageInfo) bool {
	switch pkg.Tool {
	case core.ToolHomebrew, homebrewCaskTool, core.ToolNPM, core.ToolPNPM, core.ToolBun, core.ToolPip, core.ToolUV, core.ToolGo, core.ToolGoBinary, core.ToolCargo, core.ToolPipx, core.ToolGem, core.ToolKrew:
		return true
	default:
		return false
	}
}

func runCommand(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	out := cliOutput()
	runner := dx.NewRunner(out.Stdin(), out.Stderr(), out.Stderr())
	var env []string
	if name == homebrewCommandName {
		env = []string{noAutoremove}
	}
	if err := runner.RunWithEnv(ctx, env, name, args...); err != nil {
		return fmt.Errorf("uninstall failed: %w", err)
	}
	return nil
}

func removeGoBinaryPath(binaryPath string) error {
	if err := os.Remove(binaryPath); err != nil {
		return fmt.Errorf("failed to remove %s: %w", binaryPath, err)
	}
	return nil
}

func uninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	switch pkg.Tool {
	case core.ToolHomebrew, homebrewCaskTool:
		return homebrewUninstallPlan(pkg)
	case core.ToolNPM, core.ToolPNPM, core.ToolBun:
		return javascriptUninstallPlan(pkg)
	case core.ToolPip:
		return pipUninstallPlan(pkg)
	case core.ToolUV:
		return namedPackageUninstallPlan(pkg, uvCommandName, "tool", uninstallSubcommand)
	case core.ToolCargo, core.ToolPipx, core.ToolGem, core.ToolKrew:
		return verifiedUninstallPlan(pkg)
	case core.ToolGo, core.ToolGoBinary:
		return goBinaryUninstallPlan(pkg)
	default:
		return nil, fmt.Errorf("uninstall is not supported for %s packages", pkg.Tool)
	}
}

func homebrewUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if pkg.Tool == homebrewCaskTool {
		return namedPackageUninstallPlan(pkg, homebrewCommandName, uninstallSubcommand, homebrewCaskFlag)
	}
	return namedPackageUninstallPlan(pkg, homebrewCommandName, uninstallSubcommand)
}

func verifiedUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	switch pkg.Tool {
	case core.ToolCargo:
		return cargoUninstallPlan(pkg)
	case core.ToolPipx:
		return pipxUninstallPlan(pkg)
	case core.ToolKrew:
		return krewUninstallPlan(pkg)
	default:
		return gemUninstallPlan(pkg)
	}
}

func javascriptUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	switch pkg.Tool {
	case core.ToolNPM:
		return namedPackageUninstallPlan(pkg, npmCommandName, uninstallSubcommand, npmGlobalFlag)
	case core.ToolPNPM:
		return namedPackageUninstallPlan(pkg, pnpmCommandName, removeSubcommand, npmGlobalFlag)
	default:
		return namedPackageUninstallPlan(pkg, bunCommandName, removeSubcommand, npmGlobalFlag)
	}
}

func namedPackageUninstallPlan(pkg *core.PackageInfo, commandName string, args ...string) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	plan := append([]string{commandName}, args...)
	return append(plan, pkg.Name), nil
}

func cargoUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	root, err := cargoUninstallRoot(pkg.Path)
	if err != nil {
		return nil, err
	}
	if err := verifyCargoPackage(pkg, root); err != nil {
		return nil, err
	}
	spec := pkg.Name + "@" + pkg.Version
	return []string{core.ToolCargo, uninstallSubcommand, "--root", root, spec}, nil
}

func cargoUninstallRoot(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("cargo install root is unknown; add its bin directory to PATH and run diu scan")
	}
	if err := rejectParentPathSegments(path); err != nil {
		return "", err
	}
	bin := filepath.Dir(path)
	validPath := filepath.IsAbs(path) && filepath.Base(bin) == "bin"
	if !validPath {
		return "", fmt.Errorf("invalid cargo executable path: %s", path)
	}
	return filepath.Dir(bin), nil
}

func verifyCargoPackage(pkg *core.PackageInfo, root string) error {
	binaries, err := monitors.CargoExecutables(root)
	if err != nil {
		return err
	}
	for _, current := range binaries {
		hasIdentity := current.Name == pkg.Name && current.Version == pkg.Version
		hasPath := current.Path == pkg.Path
		isInstalled := hasIdentity && hasPath
		if isInstalled {
			return nil
		}
	}
	return fmt.Errorf("cargo package %s changed since the last scan; run diu scan", pkg.Name)
}

func pipxUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	if strings.ContainsAny(pkg.Name, `/\`) {
		return nil, fmt.Errorf("invalid pipx install name: %s", pkg.Name)
	}
	if pkg.Path == "" {
		return nil, fmt.Errorf("pipx install location is unknown; run diu scan")
	}
	if err := verifyPipxPackage(pkg); err != nil {
		return nil, err
	}
	return []string{core.ToolPipx, uninstallSubcommand, pkg.Name}, nil
}

func verifyPipxPackage(pkg *core.PackageInfo) error {
	packages, err := monitors.NewPipxMonitor().GetInstalledPackages()
	if err != nil {
		return err
	}
	for _, current := range packages {
		hasIdentity := current.Name == pkg.Name && current.Version == pkg.Version
		isInstalled := hasIdentity && current.Path == pkg.Path
		if isInstalled {
			return nil
		}
	}
	return fmt.Errorf("pipx install %s changed since the last scan; run diu scan", pkg.Name)
}

func gemUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	if strings.ContainsAny(pkg.Name, `/\`) {
		return nil, fmt.Errorf("invalid gem name: %s", pkg.Name)
	}
	if pkg.Path == "" {
		return nil, fmt.Errorf("gem install location is unknown; run diu scan")
	}
	if err := monitors.VerifyRubyGemsRemoval(pkg); err != nil {
		return nil, err
	}
	root := filepath.Dir(filepath.Dir(pkg.Path))
	platform := rubyGemsPlatform(pkg)
	return []string{core.ToolGem, uninstallSubcommand, pkg.Name, "--version", pkg.Version, "--install-dir", root, "--platform", platform, "--executables", "--abort-on-dependent", "--no-user-install", "--no-force", "--no-ignore-dependencies"}, nil
}

func krewUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	isProtected := pkg.Name == core.ToolKrew || strings.ContainsAny(pkg.Name, `/\`)
	if isProtected {
		return nil, fmt.Errorf("cannot uninstall Krew plugin %q", pkg.Name)
	}
	if pkg.Path == "" {
		return nil, fmt.Errorf("krew install location is unknown; run diu scan")
	}
	if err := verifyKrewPackage(pkg); err != nil {
		return nil, err
	}
	return []string{"kubectl-krew", uninstallSubcommand, pkg.Name}, nil
}

func verifyKrewPackage(pkg *core.PackageInfo) error {
	packages, err := monitors.NewKrewMonitor().GetInstalledPackages()
	if err != nil {
		return err
	}
	for _, current := range packages {
		hasIdentity := current.Name == pkg.Name && current.Version == pkg.Version
		isInstalled := hasIdentity && current.Path == pkg.Path
		if isInstalled {
			return nil
		}
	}
	return fmt.Errorf("krew install %s changed since the last scan; run diu scan", pkg.Name)
}

func rubyGemsPlatform(pkg *core.PackageInfo) string {
	prefix := pkg.Name + "-" + pkg.Version
	suffix := strings.TrimPrefix(filepath.Base(pkg.Path), prefix)
	platform := strings.TrimPrefix(suffix, "-")
	if platform == "" {
		return "ruby"
	}
	return platform
}

func pipUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if err := validatePackageManagerName(pkg.Name); err != nil {
		return nil, err
	}
	commandName, err := firstExistingCommand(pip3CommandName, pipCommandName)
	if err != nil {
		return nil, fmt.Errorf("pip not found: %w", err)
	}
	return []string{commandName, uninstallSubcommand, pipYesFlag, pkg.Name}, nil
}

func goBinaryUninstallPlan(pkg *core.PackageInfo) ([]string, error) {
	if pkg.Path == "" {
		return nil, fmt.Errorf("go package %s has no executable path to remove", pkg.Name)
	}
	return []string{removeFilePlan}, nil
}

func printableUninstallPlan(pkg *core.PackageInfo, plan []string) []string {
	if plan[0] == homebrewCommandName {
		return append([]string{noAutoremove}, plan...)
	}
	if len(plan) != 1 {
		return plan
	}
	if plan[0] != removeFilePlan {
		return plan
	}
	return []string{"rm", pkg.Path}
}

func packageMatchesSearch(pkg *core.PackageInfo, search string) bool {
	haystack := strings.ToLower(strings.Join([]string{
		pkg.Name,
		pkg.Tool,
		pkg.Version,
		pkg.Path,
	}, " "))
	return strings.Contains(haystack, search)
}

func packageUnusedSince(pkg *core.PackageInfo, cutoff time.Time) bool {
	return pkg.LastUsed.IsZero() || pkg.LastUsed.Before(cutoff)
}

func sortPackages(packages []*core.PackageInfo) {
	slices.SortFunc(packages, func(a, b *core.PackageInfo) int {
		if order := cmp.Compare(b.UsageCount, a.UsageCount); order != 0 {
			return order
		}
		if order := b.LastUsed.Compare(a.LastUsed); order != 0 {
			return order
		}
		if order := strings.Compare(a.Tool, b.Tool); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
}
