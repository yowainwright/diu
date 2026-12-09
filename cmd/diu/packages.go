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

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/dx"
	"github.com/yowainwright/diu/internal/helpers"
	"github.com/yowainwright/diu/internal/monitors"
	"github.com/yowainwright/diu/internal/safefs"
	"github.com/yowainwright/diu/internal/storage"
)

type packageListOptions struct {
	Tool   string
	Search string
	Unused string
	Limit  int
	Format string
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
		return runPackageBrowser(canUninstall)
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
		return uninstallByName(opts.uninstallName, opts.tool, opts.shouldAssumeYes, opts.shouldDryRun)
	}

	if shouldUseInteractive(cmd, args) {
		canUninstall := true
		return runPackageBrowser(canUninstall)
	}
	return printManagedPackageList(opts)
}

func printManagedPackageList(opts managePackageOpts) error {
	packages, dependents, err := loadFilteredPackages(packageListOptions{
		Tool:   opts.tool,
		Search: opts.search,
		Limit:  defaultListLimit,
		Format: formatTable,
	})
	if err != nil {
		return err
	}
	return printPackageList(packages, formatTable, dependents)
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
		used = true
	})
	return !used
}

func loadFilteredPackages(opts packageListOptions) ([]*core.PackageInfo, map[string][]string, error) {
	store, err := openStore()
	if err != nil {
		return nil, nil, err
	}
	defer closeStore(store)

	packages, err := packageListForTool(store, "")
	if err != nil {
		return nil, nil, err
	}
	dependents := packageDependents(packages)
	filtered, err := filterPackages(packages, opts)
	if err != nil {
		return nil, nil, err
	}
	sortPackages(filtered)
	return applyPackageLimit(filtered, opts.Limit), dependents, nil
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
	if tool != homebrewCaskTool {
		return tool, name
	}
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

func runPackageBrowser(canUninstall bool) error {
	packages, dependents, err := loadFilteredPackages(packageListOptions{})
	if err != nil {
		return err
	}
	out := cliOutput()
	reader := bufio.NewReader(out.Stdin())
	prompt := dx.NewPrompter(reader, out.Stderr())
	browser := packageBrowser{
		packages:     packages,
		dependents:   dependents,
		reader:       reader,
		prompt:       prompt,
		canUninstall: canUninstall,
	}
	return browser.run()
}

type packageBrowser struct {
	packages     []*core.PackageInfo
	dependents   map[string][]string
	reader       *bufio.Reader
	prompt       *dx.Prompter
	search       string
	offset       int
	canUninstall bool
}

func (b *packageBrowser) run() error {
	for {
		done, err := b.runStep()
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
	b.resetOffset(filtered)
	printBrowserScreen(filtered, b.offset, b.search, b.canUninstall, b.dependents)
	input, err := b.prompt.Input("Action")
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

func (b *packageBrowser) resetOffset(filtered []*core.PackageInfo) {
	if b.offset >= len(filtered) {
		b.offset = 0
	}
}

func (b *packageBrowser) handleInput(input string, filtered []*core.PackageInfo) (bool, error) {
	switch input {
	case actionQuit:
		return true, nil
	case actionNext:
		b.next(filtered)
	case actionPrevious:
		b.previous()
	case actionSearch:
		return false, b.updateSearch()
	case actionUninstall:
		return false, b.uninstall(filtered)
	default:
		b.showDetails(filtered, input)
	}
	return false, nil
}

func (b *packageBrowser) next(filtered []*core.PackageInfo) {
	if b.offset+defaultPageSize < len(filtered) {
		b.offset += defaultPageSize
	}
}

func (b *packageBrowser) previous() {
	b.offset -= defaultPageSize
	if b.offset < 0 {
		b.offset = 0
	}
}

func (b *packageBrowser) updateSearch() error {
	search, err := b.prompt.Input("Search")
	if err != nil {
		return err
	}
	b.search = search
	b.offset = 0
	return nil
}

func (b *packageBrowser) uninstall(filtered []*core.PackageInfo) error {
	if !b.canUninstall {
		return nil
	}
	selection, err := b.prompt.Input("Package number")
	if err != nil {
		return err
	}
	pkg, ok := selectedPackage(filtered, b.offset, selection)
	if !ok {
		return nil
	}
	if err := confirmAndUninstall(b.reader, pkg); err != nil {
		cliOutput().Status(dx.Error, err.Error())
		return nil
	}
	return b.reloadPackages()
}

func selectedPackage(packages []*core.PackageInfo, offset int, selection string) (*core.PackageInfo, bool) {
	pkg, err := packageBySelection(packages, offset, selection)
	if err != nil {
		cliOutput().Status(dx.Error, err.Error())
		return nil, false
	}
	return pkg, true
}

func (b *packageBrowser) reloadPackages() error {
	packages, dependents, err := loadFilteredPackages(packageListOptions{})
	if err != nil {
		return err
	}
	b.packages = packages
	b.dependents = dependents
	return nil
}

func (b *packageBrowser) showDetails(filtered []*core.PackageInfo, input string) {
	pkg, ok := selectedPackage(filtered, b.offset, input)
	if !ok {
		return
	}
	printPackageDetail(pkg, b.dependents)
}

func printBrowserScreen(packages []*core.PackageInfo, offset int, search string, canUninstall bool, dependents map[string][]string) {
	out := cliOutput()
	out.UILine()
	out.UILine(out.UIStyle(dx.Highlight, "DIU Packages"))
	if search != "" {
		out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Search:"), search)
	}
	printBrowserPackages(out, packages, offset, dependents)
	printBrowserActions(out, canUninstall)
}

func printBrowserPackages(out *dx.Out, packages []*core.PackageInfo, offset int, dependents map[string][]string) {
	if len(packages) == 0 {
		out.UILine(out.UIStyle(dx.Info, "No packages found"))
		return
	}
	end := offset + defaultPageSize
	if end > len(packages) {
		end = len(packages)
	}
	writePackageTable(out.Stderr(), packages[offset:end], offset, dependents)
}

func printBrowserActions(out *dx.Out, canUninstall bool) {
	actions := []string{browserAction(out, "[number]", "details", dx.Accent)}
	if canUninstall {
		actions = append(actions, browserAction(out, "u", "uninstall", dx.Warning))
	}
	for _, action := range [][2]string{{"/", "search"}, {"n", "next"}, {"p", "previous"}, {"q", "quit"}} {
		actions = append(actions, browserAction(out, action[0], action[1], dx.Accent))
	}
	out.UILine()
	out.UILine(strings.Join(actions, "  "))
}

func browserAction(out *dx.Out, key, label string, tone dx.Tone) string {
	keyText := out.UIStyle(tone, key)
	labelText := out.UIStyle(dx.Muted, label)
	return fmt.Sprintf("%s %s", keyText, labelText)
}

func writePackageTable(writer io.Writer, packages []*core.PackageInfo, offset int, dependents map[string][]string) {
	widths := packageColumnWidths(packages, offset, dependents)
	usesHeader := fmt.Sprintf("%*s", widths[2], "uses")
	header := dx.Row(widths, "", "package", usesHeader, "last used", "required by", "description")
	_, _ = fmt.Fprintln(writer, dx.Paint(writer, dx.Muted, header))
	for _, row := range packageRows(packages, offset, dependents, writer) {
		_, _ = fmt.Fprintln(writer, row)
	}
}

func packageRows(packages []*core.PackageInfo, offset int, dependents map[string][]string, writer io.Writer) []string {
	rows := make([]string, 0, len(packages))
	widths := packageColumnWidths(packages, offset, dependents)
	for index, pkg := range packages {
		required := dependents[pkg.Tool+"/"+pkg.Name]
		values := packageRowValues(pkg, offset+index+1, required)
		values[5] = packageDescription(pkg, widths[5], writer)
		row := styledPackageRow(writer, widths, values, pkg.UsageCount)
		rows = append(rows, row)
	}
	return rows
}

func packageColumnWidths(packages []*core.PackageInfo, offset int, dependents map[string][]string) []int {
	lastSelection := strconv.Itoa(offset + len(packages))
	widths := []int{max(3, len(lastSelection)), 7, 4, 10, 11, 11}
	limits := []int{widths[0], 18, 20, 10, 16, 36}
	for index, pkg := range packages {
		required := dependents[pkg.Tool+"/"+pkg.Name]
		values := packageRowValues(pkg, offset+index+1, required)
		growPackageWidths(widths, limits, values)
	}
	return fitPackageWidths(widths)
}

func growPackageWidths(widths, limits []int, values []string) {
	for column, value := range values {
		width := min(limits[column], dx.VisibleWidth(value))
		widths[column] = max(widths[column], width)
	}
}

func fitPackageWidths(widths []int) []int {
	total := 10
	for _, width := range widths {
		total += width
	}
	excess := max(0, total-80)
	minimums := []int{3, 7, 4, 10, 11, 11}
	for _, column := range []int{5, 4, 1} {
		available := widths[column] - minimums[column]
		shrink := min(excess, available)
		widths[column] -= shrink
		excess -= shrink
	}
	return widths
}

func packageRowValues(pkg *core.PackageInfo, selection int, required []string) []string {
	name := packageText(pkg.Name)
	uses := strconv.Itoa(pkg.UsageCount)
	last := formatLastUsed(pkg.LastUsed)
	requiredBy := packageNames(required)
	description := packageText(pkg.Description)
	if dx.HTTPURL(pkg.Homepage) != "" {
		description += " " + packageProjectMarker
	}
	return []string{strconv.Itoa(selection), name, uses, last, requiredBy, description}
}

func styledPackageRow(writer io.Writer, widths []int, values []string, usageCount int) string {
	usageTone := packageUsageTone(usageCount)
	tones := []dx.Tone{dx.Muted, dx.Accent, usageTone, dx.Muted, dx.Highlight, dx.White}
	cells := make([]string, len(values))
	for column, value := range values {
		value = dx.Truncate(value, widths[column])
		if column == 2 {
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
	markerWidth := len(packageProjectMarker) + 1
	description = dx.Truncate(description, width-markerWidth)
	marker := dx.Hyperlink(writer, packageProjectMarker, homepage)
	return fmt.Sprintf("%s %s", description, marker)
}

func printPackageDetail(pkg *core.PackageInfo, dependents map[string][]string) {
	out := cliOutput()
	out.UILine()
	out.UILine(out.UIStyle(dx.Accent, pkg.Name))
	out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Tool:"), pkg.Tool)
	out.UIPrintf("%s %d\n", out.UIStyle(dx.Muted, "Used:"), pkg.UsageCount)
	out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Last:"), formatLastUsed(pkg.LastUsed))
	out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Description:"), packageText(pkg.Description))
	out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Required by:"), packageNames(dependents[pkg.Tool+"/"+pkg.Name]))
	out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Depends on:"), packageNames(pkg.Dependencies))
	if homepage := dx.HTTPURL(pkg.Homepage); homepage != "" {
		out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Project:"), homepage)
	}
	if pkg.Version != "" {
		out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Version:"), pkg.Version)
	}
	if pkg.Path != "" {
		out.UIPrintf("%s %s\n", out.UIStyle(dx.Muted, "Path:"), pkg.Path)
	}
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

func packageBySelection(packages []*core.PackageInfo, offset int, input string) (*core.PackageInfo, error) {
	selection, err := strconv.Atoi(strings.TrimSpace(input))
	if err != nil {
		return nil, fmt.Errorf("invalid selection: %s", input)
	}
	index := selection - 1
	if index < 0 {
		return nil, fmt.Errorf("selection out of range: %d", selection)
	}
	if index >= len(packages) {
		return nil, fmt.Errorf("selection out of range: %d", selection)
	}
	return packages[index], nil
}

func confirmAndUninstall(reader *bufio.Reader, pkg *core.PackageInfo) error {
	if !supportsUninstall(pkg) {
		return fmt.Errorf("uninstall is not supported for %s packages", pkg.Tool)
	}
	prompt := dx.NewPrompter(reader, cliOutput().Stderr())
	message := fmt.Sprintf("Type %s to uninstall %s", pkg.Name, pkg.Name)
	if err := prompt.Require(message, pkg.Name); err != nil {
		if errors.Is(err, dx.ErrCancelled) {
			return errors.New("uninstall cancelled")
		}
		return fmt.Errorf("failed to read uninstall confirmation: %w", err)
	}
	shouldAssumeYes := false
	return uninstallPackage(pkg, shouldAssumeYes)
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
		return printDryRunUninstall(pkg)
	}

	confirmed := true
	return uninstallPackage(pkg, confirmed)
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

func uninstallPackage(pkg *core.PackageInfo, shouldAssumeYes bool) error {
	if !shouldAssumeYes {
		if !supportsUninstall(pkg) {
			return fmt.Errorf("uninstall is not supported for %s packages", pkg.Tool)
		}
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
	defaultPageSize              = 12
	homebrewCommandName          = "brew"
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
	packageProjectMarker         = "[->]"
)

func formatLastUsed(lastUsed time.Time) string {
	if lastUsed.IsZero() {
		return "never"
	}
	return lastUsed.Format("2006-01-02")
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
	if err := runner.Run(ctx, name, args...); err != nil {
		return fmt.Errorf("uninstall failed: %w", err)
	}
	return nil
}

func removeGoBinary(pkg *core.PackageInfo) error {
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
	return removeGoBinaryPath(binaryPath)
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
