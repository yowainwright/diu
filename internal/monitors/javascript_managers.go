package monitors

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/helpers"
)

type nodePackageMetadata struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Homepage    string `json:"homepage"`
}

var nodeName = regexp.MustCompile(`^(@[a-zA-Z0-9_~-][a-zA-Z0-9_.~-]*/)?[a-zA-Z0-9_~][a-zA-Z0-9_.~-]*$`)

const (
	pnpmCommandName = "pnpm"
	bunCommandName  = "bun"

	jsGlobalShortFlag = "-g"
	jsGlobalLongFlag  = "--global"
)

type PNPMMonitor struct {
	*BaseMonitor
}

func NewPNPMMonitor() Monitor {
	return &PNPMMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolPNPM),
	}
}

func (m *PNPMMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath(pnpmCommandName); err != nil {
		return fmt.Errorf("pnpm not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *PNPMMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	return parseJavaScriptManagerCommand(core.ToolPNPM, cmd, args), nil
}

//nolint:legibility // Monitor interface requires this method name.
func (m *PNPMMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	output, err := managerOutput(nil, pnpmCommandName, "list", jsGlobalShortFlag, "--depth=0", "--json")
	if err == nil && len(output) > 0 {
		if packages, parseErr := parseNodePackageJSON(core.ToolPNPM, output); parseErr == nil {
			return nodePackagesWithMetadata(core.ToolPNPM, packages, output), nil
		}
	}

	output, err = managerOutput(nil, pnpmCommandName, "list", jsGlobalShortFlag, "--depth=0")
	if err != nil {
		return nil, globalPackageListError(pnpmCommandName, err)
	}
	packages := parseSimplePackageLines(core.ToolPNPM, string(output))
	return nodePackagesWithMetadata(core.ToolPNPM, packages, output), nil
}

type BunMonitor struct {
	*BaseMonitor
}

func NewBunMonitor() Monitor {
	return &BunMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolBun),
	}
}

func (m *BunMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath(bunCommandName); err != nil {
		return fmt.Errorf("bun not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *BunMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	return parseJavaScriptManagerCommand(core.ToolBun, cmd, args), nil
}

//nolint:legibility // Monitor interface requires this method name.
func (m *BunMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	output, err := managerOutput(nil, bunCommandName, "pm", "ls", jsGlobalShortFlag, "--json")
	if err == nil && len(output) > 0 {
		if packages, parseErr := parseNodePackageJSON(core.ToolBun, output); parseErr == nil {
			return nodePackagesWithMetadata(core.ToolBun, packages, output), nil
		}
	}

	output, err = managerOutput(nil, bunCommandName, "pm", "ls", jsGlobalShortFlag)
	if err != nil {
		if len(output) == 0 && missingBunGlobalManifest(err) {
			return nil, nil
		}
		return nil, globalPackageListError(bunCommandName, err)
	}
	packages := parseSimplePackageLines(core.ToolBun, string(output))
	return nodePackagesWithMetadata(core.ToolBun, packages, output), nil
}

func nodePackagesWithMetadata(tool string, packages []*core.PackageInfo, output []byte) []*core.PackageInfo {
	root := nodeGlobalPackageRoot(tool, packages, output)
	for _, pkg := range packages {
		path := nodeInstalledPackagePath(pkg, root)
		pkg.Path = ""
		if path != "" {
			applyInstalledNodeMetadata(pkg, path)
		}
	}
	return packages
}

func nodeGlobalPackageRoot(tool string, packages []*core.PackageInfo, listing []byte) string {
	missingPath := slices.ContainsFunc(packages, func(pkg *core.PackageInfo) bool {
		return absoluteNodePackagePath(pkg.Path) == ""
	})
	if !missingPath {
		return ""
	}
	if tool == core.ToolBun {
		return bunGlobalPackageRoot(listing)
	}
	output, err := managerOutput(nil, tool, "root", jsGlobalShortFlag)
	if err != nil {
		return ""
	}
	return absoluteNodePackagePath(strings.TrimSpace(string(output)))
}

func bunGlobalPackageRoot(output []byte) string {
	if json.Valid(output) {
		listing, err := managerOutput(nil, bunCommandName, "pm", "ls", jsGlobalShortFlag)
		if err != nil {
			return ""
		}
		output = listing
	}
	line, _, _ := strings.Cut(string(output), "\n")
	path, _, found := strings.Cut(line, " node_modules (")
	if !found {
		return ""
	}
	path = absoluteNodePackagePath(path)
	if path == "" {
		return ""
	}
	return filepath.Join(path, npmNodeModulesMarker)
}

func nodeInstalledPackagePath(pkg *core.PackageInfo, root string) string {
	if !validNodePackageName(pkg.Name) {
		return ""
	}
	path := absoluteNodePackagePath(pkg.Path)
	if path != "" {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		return resolved
	}
	if root == "" {
		return ""
	}
	return installedPath(root, pkg.Name)
}

func absoluteNodePackagePath(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	if strings.ContainsAny(path, "\r\n\x00") {
		return ""
	}
	return filepath.Clean(path)
}

func validNodePackageName(name string) bool {
	return fs.ValidPath(name) && nodeName.MatchString(name)
}

func applyInstalledNodeMetadata(pkg *core.PackageInfo, path string) {
	content := metadataFile(path, "package.json")
	var metadata nodePackageMetadata
	if err := json.Unmarshal(content, &metadata); err != nil {
		return
	}
	if !nodeMetadataMatches(metadata, pkg) {
		return
	}
	pkg.Path = path
	pkg.Description = metadata.Description
	pkg.Homepage = metadata.Homepage
}

func nodeMetadataMatches(metadata nodePackageMetadata, pkg *core.PackageInfo) bool {
	if metadata.Name == "" {
		return false
	}
	if metadata.Version == "" {
		return false
	}
	hasIdentity := metadata.Name == pkg.Name && metadata.Version == pkg.Version
	return hasIdentity
}

func missingBunGlobalManifest(err error) bool {
	var exitErr *exec.ExitError
	missingManifestExit := errors.As(err, &exitErr) && exitErr.ExitCode() == 1
	if !missingManifestExit {
		return false
	}
	lines := strings.Split(strings.TrimSpace(string(exitErr.Stderr)), "\n")
	if len(lines) != 2 {
		return false
	}
	missingManifest := strings.HasPrefix(lines[0], "error: No package.json was found for directory \"")
	initializationHint := lines[1] == "note: Run \"bun init\" to initialize a project"
	return missingManifest && initializationHint
}

func globalPackageListError(tool string, err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		diagnostic := strings.TrimSpace(string(exitErr.Stderr))
		if diagnostic != "" {
			return fmt.Errorf("failed to list global %s packages: %w: %s", tool, err, diagnostic)
		}
	}
	return fmt.Errorf("failed to list global %s packages: %w", tool, err)
}

func parseJavaScriptManagerCommand(tool, cmd string, args []string) *core.ExecutionRecord {
	record := newExecutionRecord(tool, cmd, args)
	if len(args) == 0 {
		return record
	}
	subcommand := args[0]
	record.Metadata["subcommand"] = subcommand
	record.Metadata["global"] = slices.Contains(args, jsGlobalShortFlag) || slices.Contains(args, jsGlobalLongFlag)
	applyJavaScriptSubcommand(record, subcommand, args)
	return record
}

func applyJavaScriptSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "install", "i", "add":
		applyJavaScriptInstall(record, args)
	case "uninstall", "remove", "rm", "r", "un":
		applyJavaScriptUninstall(record, args)
	case "update", "up", "upgrade":
		applyJavaScriptUpdate(record, args)
	case "list", "ls", "pm":
		record.Metadata["action"] = "list"
	case "run", "run-script":
		applyJavaScriptRun(record, args)
	case "dlx", "x", "exec":
		record.Metadata["action"] = "exec"
		setJavaScriptExecPackage(record, args)
	}
}

func applyJavaScriptInstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = extractJavaScriptPackages(args[1:])
	record.Metadata["action"] = "install"
}

func applyJavaScriptUninstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = extractJavaScriptPackages(args[1:])
	record.Metadata["action"] = "uninstall"
}

func applyJavaScriptUpdate(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = extractJavaScriptPackages(args[1:])
	if len(record.PackagesAffected) == 0 {
		record.Metadata["update_all"] = true
	}
}

func applyJavaScriptRun(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "run"
	if len(args) > 1 {
		record.Metadata["script"] = args[1]
	}
}

func setJavaScriptExecPackage(record *core.ExecutionRecord, args []string) {
	if len(args) <= 1 {
		return
	}
	if strings.HasPrefix(args[1], "-") {
		return
	}
	if pkg := cleanJavaScriptPackageSpec(args[1]); pkg != "" {
		record.PackagesAffected = []string{pkg}
	}
}

func extractJavaScriptPackages(args []string) []string {
	valueFlags := javaScriptValueFlags()
	var packages []string
	skipNext := false
	for _, arg := range args {
		if skipJavaScriptPackageArg(arg, valueFlags, &skipNext) {
			continue
		}
		if pkg := cleanJavaScriptPackageSpec(arg); pkg != "" {
			packages = append(packages, pkg)
		}
	}
	return packages
}

func javaScriptValueFlags() map[string]bool {
	return map[string]bool{
		"--registry": true,
		"--scope":    true,
		"--tag":      true,
		"--dir":      true,
		"--filter":   true,
		"-C":         true,
	}
}

func skipJavaScriptPackageArg(arg string, valueFlags map[string]bool, skipNext *bool) bool {
	if *skipNext {
		*skipNext = false
		return true
	}
	if arg == "" {
		return true
	}
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	if valueFlags[arg] {
		*skipNext = true
	}
	return true
}

func cleanJavaScriptPackageSpec(spec string) string {
	spec = strings.TrimSpace(spec)
	if invalidJavaScriptPackageSpec(spec) {
		return ""
	}
	if strings.HasPrefix(spec, "@") {
		return cleanScopedJavaScriptPackageSpec(spec)
	}
	if at := strings.Index(spec, "@"); at > 0 {
		return spec[:at]
	}
	return spec
}

func invalidJavaScriptPackageSpec(spec string) bool {
	if spec == "" {
		return true
	}
	if strings.HasPrefix(spec, ".") {
		return true
	}
	return strings.Contains(spec, "://")
}

func cleanScopedJavaScriptPackageSpec(spec string) string {
	segments := strings.Split(spec, "/")
	if len(segments) == 0 {
		return ""
	}
	if len(segments) <= 1 {
		return spec
	}
	name := segments[0] + "/" + segments[1]
	if at := strings.LastIndex(name, "@"); at > 0 {
		return name[:at]
	}
	return name
}

type nodePackageInfo struct {
	Version string `json:"version"`
	Path    string `json:"path"`
}

type nodePackageList struct {
	Dependencies         map[string]nodePackageInfo `json:"dependencies"`
	DevDependencies      map[string]nodePackageInfo `json:"devDependencies"`
	OptionalDependencies map[string]nodePackageInfo `json:"optionalDependencies"`
}

func parseNodePackageJSON(tool string, output []byte) ([]*core.PackageInfo, error) {
	var projects []nodePackageList
	if err := json.Unmarshal(output, &projects); err == nil {
		return packagesFromNodeLists(tool, projects), nil
	}

	var project nodePackageList
	if err := json.Unmarshal(output, &project); err == nil {
		return packagesFromNodeLists(tool, []nodePackageList{project}), nil
	}

	var direct map[string]nodePackageInfo
	if err := json.Unmarshal(output, &direct); err == nil {
		return packagesFromNodeDeps(tool, direct), nil
	}

	return nil, fmt.Errorf("unsupported package JSON")
}

func packagesFromNodeLists(tool string, projects []nodePackageList) []*core.PackageInfo {
	seen := make(map[string]nodePackageInfo)
	for _, project := range projects {
		maps.Copy(seen, project.Dependencies)
		maps.Copy(seen, project.DevDependencies)
		maps.Copy(seen, project.OptionalDependencies)
	}
	return packagesFromNodeDeps(tool, seen)
}

func packagesFromNodeDeps(tool string, deps map[string]nodePackageInfo) []*core.PackageInfo {
	names := slices.Sorted(maps.Keys(deps))
	return helpers.Map(names, func(name string) *core.PackageInfo {
		info := deps[name]
		return &core.PackageInfo{
			Name:        name,
			Version:     info.Version,
			Tool:        tool,
			InstallDate: time.Now(),
			Path:        info.Path,
		}
	})
}

func parseSimplePackageLines(tool, output string) []*core.PackageInfo {
	packages, _ := helpers.ScanLines(strings.NewReader(output), func(line string) (*core.PackageInfo, bool) {
		pkg := simplePackageFromLine(tool, line)
		return pkg, pkg != nil
	})
	return packages
}

func simplePackageFromLine(tool, line string) *core.PackageInfo {
	name, version, ok := simplePackageParts(line)
	if !ok {
		return nil
	}
	return &core.PackageInfo{
		Name:        name,
		Version:     version,
		Tool:        tool,
		InstallDate: time.Now(),
	}
}

func simplePackageParts(line string) (string, string, bool) {
	line = normalizeSimplePackageLine(line)
	if skipSimplePackageLine(line) {
		return "", "", false
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", "", false
	}
	name, version := splitPackageVersion(fields[0])
	if name == "" {
		return "", "", false
	}
	version = packageVersionFromFields(version, fields)
	return name, version, true
}

func normalizeSimplePackageLine(line string) string {
	line = strings.TrimSpace(line)
	line = trimTreeLinePrefix(line)
	return strings.TrimPrefix(line, "- ")
}

func trimTreeLinePrefix(line string) string {
	line = strings.TrimPrefix(line, "├── ")
	line = strings.TrimPrefix(line, "└── ")
	line = strings.TrimPrefix(line, "├─┬ ")
	return strings.TrimPrefix(line, "└─┬ ")
}

func skipSimplePackageLine(line string) bool {
	if line == "" {
		return true
	}
	if strings.HasSuffix(line, ":") {
		return true
	}
	return strings.HasPrefix(line, "/")
}

func packageVersionFromFields(version string, fields []string) string {
	if version != "" {
		return version
	}
	if len(fields) <= 1 {
		return ""
	}
	if !looksLikeVersion(fields[1]) {
		return ""
	}
	return fields[1]
}

func splitPackageVersion(value string) (string, string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", ""
	}
	if strings.HasPrefix(value, "@") {
		at := strings.LastIndex(value, "@")
		if at > 0 {
			return value[:at], value[at+1:]
		}
		return value, ""
	}
	if at := strings.LastIndex(value, "@"); at > 0 {
		return value[:at], value[at+1:]
	}
	return value, ""
}

func looksLikeVersion(value string) bool {
	value = strings.TrimPrefix(value, "v")
	if value == "" {
		return false
	}
	hasNumericPrefix := value[0] >= '0' && value[0] <= '9'
	return hasNumericPrefix
}
