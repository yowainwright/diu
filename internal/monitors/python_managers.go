package monitors

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/textproto"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/helpers"
)

const (
	pipCommandName    = "pip"
	pip3CommandName   = "pip3"
	uvCommandName     = "uv"
	poetryCommandName = "poetry"
	pythonListFormat  = "--format=json"
)

var distributionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

var pythonPackageValueFlags = map[string]bool{
	"-r":                true,
	"--requirement":     true,
	"-c":                true,
	"--constraint":      true,
	"-i":                true,
	"--index-url":       true,
	"--extra-index-url": true,
	"-f":                true,
	"--find-links":      true,
	"--trusted-host":    true,
	"--python":          true,
	"--python-version":  true,
	"--platform":        true,
	"--target":          true,
	"--prefix":          true,
	"--root":            true,
	"--group":           true,
	"--with":            true,
	"--without":         true,
	"--from":            true,
	"-E":                true,
	"--extras":          true,
}

type PipMonitor struct {
	*BaseMonitor
	commandName string
}

func NewPipMonitor() Monitor {
	return &PipMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolPip),
		commandName: pipCommandName,
	}
}

func (m *PipMonitor) Initialize(config *core.Config) error {
	commandName, err := firstAvailableCommand(pip3CommandName, pipCommandName)
	if err != nil {
		return fmt.Errorf("pip not found: %w", err)
	}
	m.commandName = commandName
	return m.BaseMonitor.Initialize(config)
}

func (m *PipMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	record := newExecutionRecord(core.ToolPip, cmd, args)
	if len(args) == 0 {
		return record, nil
	}
	applyPipSubcommand(record, args[0], args[1:])
	return record, nil
}

func applyPipSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	record.Metadata["subcommand"] = subcommand
	switch subcommand {
	case "install":
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = "install"
	case "uninstall", "remove":
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = "uninstall"
	case "list":
		record.Metadata["action"] = "list"
	case "freeze":
		record.Metadata["action"] = "freeze"
	case "show":
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = "show"
	}
}

//nolint:legibility // Monitor interface requires this method name.
func (m *PipMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	packages, err := m.listInstalledPackages()
	if err == nil {
		enrichPip(m.commandName, packages)
	}
	return packages, err
}

func (m *PipMonitor) listInstalledPackages() ([]*core.PackageInfo, error) {
	jsonOutput := true
	output, err := runPipListCommandOutput(m.commandName, jsonOutput)
	hasOutput := err == nil && len(output) > 0
	if hasOutput {
		if packages, parseErr := parsePythonPackageJSON(core.ToolPip, output); parseErr == nil {
			return packages, nil
		}
	}

	jsonOutput = false
	output, err = runPipListCommandOutput(m.commandName, jsonOutput)
	failed := err != nil && len(output) == 0
	if failed {
		return nil, fmt.Errorf("failed to list pip packages: %w", err)
	}
	return parsePythonPackageLines(core.ToolPip, string(output)), nil
}

type UVMonitor struct {
	*BaseMonitor
}

func NewUVMonitor() Monitor {
	return &UVMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolUV),
	}
}

func (m *UVMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath(uvCommandName); err != nil {
		return fmt.Errorf("uv not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *UVMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	record := newExecutionRecord(core.ToolUV, cmd, args)
	if len(args) == 0 {
		return record, nil
	}
	applyUVSubcommand(record, args[0], args[1:])
	return record, nil
}

func applyUVSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	record.Metadata["subcommand"] = subcommand
	switch subcommand {
	case "pip":
		parseUVPipCommand(record, args)
	case "tool":
		parseUVToolCommand(record, args)
	case "add":
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = "add"
	case "remove":
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = "remove"
	case "sync", "lock", "run":
		record.Metadata["action"] = subcommand
	}
}

//nolint:legibility // Monitor interface requires this method name.
func (m *UVMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	output, err := managerOutput(nil, uvCommandName, "tool", "list")
	if err != nil {
		return nil, fmt.Errorf("failed to list uv tools: %w", err)
	}
	packages := parseUVToolList(string(output))
	enrichUVToolMetadata(packages)
	return packages, nil
}

type PoetryMonitor struct {
	*BaseMonitor
}

func NewPoetryMonitor() Monitor {
	return &PoetryMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolPoetry),
	}
}

func (m *PoetryMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath(poetryCommandName); err != nil {
		return fmt.Errorf("poetry not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *PoetryMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	record := newExecutionRecord(core.ToolPoetry, cmd, args)
	if len(args) == 0 {
		return record, nil
	}
	applyPoetrySubcommand(record, args[0], args[1:])
	return record, nil
}

func applyPoetrySubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	record.Metadata["subcommand"] = subcommand

	if isPoetryPackageAction(subcommand) {
		record.PackagesAffected = extractPythonPackages(args)
		record.Metadata["action"] = subcommand
		return
	}
	if isPoetryLifecycleAction(subcommand) {
		record.Metadata["action"] = subcommand
		return
	}
	if subcommand == "self" {
		parsePoetrySelfCommand(record, args)
	}
}

func isPoetryPackageAction(subcommand string) bool {
	switch subcommand {
	case "add", "remove", "update", "show":
		return true
	default:
		return false
	}
}

func isPoetryLifecycleAction(subcommand string) bool {
	switch subcommand {
	case "install", "sync", "lock":
		return true
	default:
		return false
	}
}

//nolint:legibility // Monitor interface requires this method name.
func (m *PoetryMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	return nil, nil
}

func firstAvailableCommand(names ...string) (string, error) {
	var lastErr error
	for _, name := range names {
		_, err := exec.LookPath(name)
		if err == nil {
			return name, nil
		}
		lastErr = err
	}
	return "", lastErr
}

func runPipListCommandOutput(commandName string, isFormatted bool) ([]byte, error) {
	supported := commandName == pip3CommandName || commandName == pipCommandName
	if !supported {
		return nil, fmt.Errorf("unsupported pip command: %s", commandName)
	}
	args := []string{"list"}
	if isFormatted {
		args = append(args, pythonListFormat)
	}
	return managerOutput(nil, commandName, args...)
}

func parseUVPipCommand(record *core.ExecutionRecord, args []string) {
	if len(args) == 0 {
		return
	}
	pipCommand := args[0]
	record.Metadata["pip_command"] = pipCommand
	switch pipCommand {
	case "install":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "pip_install"
	case "uninstall":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "pip_uninstall"
	case "list":
		record.Metadata["action"] = "pip_list"
	case "freeze":
		record.Metadata["action"] = "pip_freeze"
	}
}

func parseUVToolCommand(record *core.ExecutionRecord, args []string) {
	if len(args) == 0 {
		return
	}
	toolCommand := args[0]
	record.Metadata["tool_command"] = toolCommand
	switch toolCommand {
	case "install":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "tool_install"
	case "uninstall":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "tool_uninstall"
	case "run":
		record.PackagesAffected = uvToolRunPackages(args[1:])
		record.Metadata["action"] = "tool_run"
	case "list":
		record.Metadata["action"] = "tool_list"
	}
}

func uvToolRunPackages(args []string) []string {
	command, from := uvToolRunTarget(args)
	if command == "" {
		return nil
	}
	spec, _, _ := strings.Cut(command, "@")
	if from != "" {
		spec = from
	}
	pkg := cleanPythonPackageSpec(spec)
	if pkg == "" {
		return nil
	}
	return []string{pkg}
}

func uvToolRunTarget(args []string) (string, string) {
	from := ""
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			return firstToolRunArgument(args), from
		}
		if !strings.HasPrefix(arg, "-") {
			return arg, from
		}
		flag, value, remaining := uvToolRunOption(arg, args)
		args = remaining
		if flag == "--from" {
			from = value
		}
	}
	return "", from
}

func firstToolRunArgument(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func uvToolRunOption(arg string, args []string) (string, string, []string) {
	flag, value, hasValue := strings.Cut(arg, "=")
	if hasValue {
		return flag, value, args
	}
	consumesNext := uvToolRunValueFlag(flag) && len(args) > 0
	if consumesNext {
		return flag, args[0], args[1:]
	}
	return flag, "", args
}

func uvToolRunValueFlag(flag string) bool {
	switch flag {
	case "-w", "--with-editable", "--with-requirements", "--constraints", "-b", "--build-constraints", "--build-constraint", "--overrides", "--env-file":
		return true
	case "--python-platform", "--torch-backend", "--index", "--default-index", "--index-strategy", "--keyring-provider":
		return true
	case "-P", "--upgrade-package", "--resolution", "--prerelease", "--fork-strategy", "--exclude-newer", "--exclude-newer-package", "--no-sources-package":
		return true
	case "--reinstall-package", "--link-mode", "-C", "--config-setting", "--config-settings", "--config-settings-package", "--no-build-isolation-package", "--no-build-package", "--no-binary-package":
		return true
	case "--cache-dir", "--refresh-package", "-p", "--color", "--allow-insecure-host", "--directory", "--project", "--config-file":
		return true
	default:
		return pythonPackageValueFlags[flag]
	}
}

func parsePoetrySelfCommand(record *core.ExecutionRecord, args []string) {
	if len(args) == 0 {
		return
	}
	selfCommand := args[0]
	record.Metadata["self_command"] = selfCommand
	switch selfCommand {
	case "add":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "self_add"
	case "remove":
		record.PackagesAffected = extractPythonPackages(args[1:])
		record.Metadata["action"] = "self_remove"
	case "show":
		record.Metadata["action"] = "self_show"
	}
}

func extractPythonPackages(args []string) []string {
	var packages []string
	skipNext := false
	for _, arg := range args {
		if skipNext {
			skipNext = false
			continue
		}
		pkg, skipsNextArg := pythonPackageFromArg(arg)
		if skipsNextArg {
			skipNext = true
			continue
		}
		if pkg != "" {
			packages = append(packages, pkg)
		}
	}
	return packages
}

func pythonPackageFromArg(arg string) (string, bool) {
	if arg == "" {
		return "", false
	}
	if strings.HasPrefix(arg, "-") {
		return "", pythonPackageValueFlags[arg]
	}
	return cleanPythonPackageSpec(arg), false
}

func cleanPythonPackageSpec(spec string) string {
	spec = strings.Trim(strings.TrimSpace(spec), `"'`)
	if skipsPythonPackageSpec(spec) {
		return ""
	}
	if at := strings.Index(spec, " @ "); at > 0 {
		spec = spec[:at]
	}
	if bracket := strings.Index(spec, "["); bracket > 0 {
		spec = spec[:bracket]
	}
	if op := strings.IndexAny(spec, "=<>!~"); op > 0 {
		spec = spec[:op]
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return ""
	}
	return spec
}

func skipsPythonPackageSpec(spec string) bool {
	isEmpty := spec == ""
	isCurrentDir := spec == "."
	isRelativePath := strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")
	isAbsolutePath := strings.HasPrefix(spec, "/")
	isURL := strings.Contains(spec, "://")
	skipSpec := isEmpty || isCurrentDir || isRelativePath || isAbsolutePath || isURL
	return skipSpec
}

func parsePythonPackageJSON(tool string, output []byte) ([]*core.PackageInfo, error) {
	var raw []pythonPackageJSON
	if err := json.Unmarshal(output, &raw); err != nil {
		return nil, err
	}
	packages := helpers.FilterMap(raw, func(item pythonPackageJSON) (*core.PackageInfo, bool) {
		if item.Name == "" {
			return nil, false
		}
		pkg := &core.PackageInfo{
			Name:        item.Name,
			Version:     item.Version,
			Tool:        tool,
			InstallDate: time.Now(),
		}
		return pkg, true
	})
	return packages, nil
}

func parsePythonPackageLines(tool, output string) []*core.PackageInfo {
	packages, _ := helpers.ScanLines(strings.NewReader(output), func(line string) (*core.PackageInfo, bool) {
		pkg := pythonPackageFromLine(tool, line)
		return pkg, pkg != nil
	})
	return packages
}

func pythonPackageFromLine(tool, line string) *core.PackageInfo {
	line = strings.TrimSpace(line)
	if skipPythonPackageLine(line) {
		return nil
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return nil
	}
	return &core.PackageInfo{
		Name:        fields[0],
		Version:     fields[1],
		Tool:        tool,
		InstallDate: time.Now(),
	}
}

func skipPythonPackageLine(line string) bool {
	if line == "" {
		return true
	}
	if strings.HasPrefix(line, "Package ") {
		return true
	}
	return strings.HasPrefix(line, "---")
}

func parseUVToolList(output string) []*core.PackageInfo {
	packages, _ := helpers.ScanLines(strings.NewReader(output), func(line string) (*core.PackageInfo, bool) {
		pkg := parseUVToolPackage(line)
		return pkg, pkg != nil
	})
	return packages
}

func parseUVToolPackage(text string) *core.PackageInfo {
	line := strings.TrimSpace(text)
	if skipUVToolLine(line) {
		return nil
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	return &core.PackageInfo{
		Name:        fields[0],
		Version:     uvToolVersion(fields),
		Tool:        core.ToolUV,
		InstallDate: time.Now(),
	}
}

func uvToolVersion(fields []string) string {
	hasVersion := len(fields) > 1 && looksLikeVersion(fields[1])
	if hasVersion {
		return fields[1]
	}
	return ""
}

func skipUVToolLine(line string) bool {
	if line == "" {
		return true
	}
	return strings.HasPrefix(line, "-")
}

func enrichUVToolMetadata(packages []*core.PackageInfo) {
	if len(packages) == 0 {
		return
	}
	output, err := managerOutput(nil, uvCommandName, "tool", "dir")
	root := strings.TrimSpace(string(output))
	unavailable := err != nil || !filepath.IsAbs(root)
	if unavailable {
		return
	}
	for _, pkg := range packages {
		if !validPipxName(pkg.Name) {
			continue
		}
		pkg.Path = installedPath(root, pkg.Name)
		enrichPythonEnvironment(pkg, pkg.Path, pkg.Name)
	}
}

func enrichPythonEnvironment(pkg *core.PackageInfo, environment, distribution string) {
	if environment == "" {
		return
	}
	for _, path := range pythonEnvironmentMetadataPaths(environment) {
		header := readPythonMetadataHeader(environment, path)
		if !pythonMetadataMatches(header, distribution, pkg.Version) {
			continue
		}
		pkg.Description = pythonMetadataValue(header.Get("Summary"))
		pkg.Homepage = pythonHomepage(header.Get("Home-Page"), header.Values("Project-URL"))
		return
	}
}

func pythonEnvironmentMetadataPaths(environment string) []string {
	var paths []string
	for _, library := range []string{"lib", "lib64"} {
		pattern := filepath.Join(environment, library, "python*", "site-packages", "*.dist-info", "METADATA")
		matches, _ := filepath.Glob(pattern)
		paths = append(paths, matches...)
	}
	pattern := filepath.Join(environment, "Lib", "site-packages", "*.dist-info", "METADATA")
	matches, _ := filepath.Glob(pattern)
	return append(paths, matches...)
}

func readPythonMetadataHeader(root, path string) textproto.MIMEHeader {
	name, err := filepath.Rel(root, path)
	if err != nil {
		return nil
	}
	content := metadataFile(root, name)
	reader := bufio.NewReader(bytes.NewReader(content))
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	if err != nil {
		return nil
	}
	return header
}

func pythonMetadataMatches(header textproto.MIMEHeader, name, version string) bool {
	nameMatches := normalizedPythonPackageName(header.Get("Name")) == normalizedPythonPackageName(name)
	versionMatches := header.Get("Version") == strings.TrimPrefix(version, "v")
	return nameMatches && versionMatches
}

func enrichPip(command string, packages []*core.PackageInfo) {
	output, err := managerOutput(nil, command, "inspect", "--disable-pip-version-check")
	if err != nil {
		return
	}
	var report pythonInspectReport
	invalid := json.Unmarshal(output, &report) != nil || report.Version != "1"
	if invalid {
		return
	}
	byName, names := pipIndex(packages)
	for _, item := range report.Installed {
		applyInspection(byName, item)
	}
	for batch := range slices.Chunk(names, 100) {
		pipRequirements(command, batch, byName)
	}
}

func applyInspection(packages map[string]*core.PackageInfo, item pythonInspectItem) {
	meta := item.Metadata
	pkg := packages[normalizedPythonPackageName(meta.Name)]
	mismatch := pkg == nil || pkg.Version != meta.Version
	if mismatch {
		return
	}
	pkg.Description = pythonMetadataValue(meta.Summary)
	pkg.Homepage = pythonHomepage(meta.Homepage, meta.ProjectURLs)
	if filepath.IsAbs(item.Path) {
		pkg.Path = filepath.Clean(item.Path)
	}
}

func pipRequirements(command string, names []string, packages map[string]*core.PackageInfo) {
	args := append([]string{"show", "--disable-pip-version-check"}, names...)
	output, err := managerOutput(nil, command, args...)
	if err != nil {
		return
	}
	for _, record := range strings.Split(string(output), "\n---\n") {
		fields := pipFields(record)
		pkg := packages[normalizedPythonPackageName(fields["Name"])]
		mismatch := pkg == nil || pkg.Version != fields["Version"]
		if mismatch {
			continue
		}
		if requires, ok := fields["Requires"]; ok {
			pkg.Dependencies = activeRequirements(requires, packages)
		}
	}
}

func activeRequirements(value string, packages map[string]*core.PackageInfo) []string {
	names := []string{}
	if value == "" {
		return names
	}
	for _, name := range strings.Split(value, ",") {
		canonical := normalizedPythonPackageName(strings.TrimSpace(name))
		if !distributionName.MatchString(canonical) {
			return nil
		}
		if pkg := packages[canonical]; pkg != nil {
			canonical = pkg.Name
		}
		names = append(names, canonical)
	}
	return names
}

func pipIndex(packages []*core.PackageInfo) (map[string]*core.PackageInfo, []string) {
	byName := make(map[string]*core.PackageInfo)
	var names []string
	for _, pkg := range packages {
		if !distributionName.MatchString(pkg.Name) {
			continue
		}
		name := normalizedPythonPackageName(pkg.Name)
		names = append(names, name)
		byName[name] = pkg
	}
	return byName, names
}

func pipFields(record string) map[string]string {
	fields := make(map[string]string)
	for line := range strings.Lines(record) {
		key, value, ok := strings.Cut(line, ":")
		if ok {
			fields[key] = strings.TrimSpace(value)
		}
	}
	return fields
}

func normalizedPythonPackageName(name string) string {
	separators := regexp.MustCompile(`[-_.]+`)
	return separators.ReplaceAllString(strings.ToLower(name), "-")
}

func pythonHomepage(legacy string, projectURLs []string) string {
	for _, projectURL := range projectURLs {
		label, address, found := strings.Cut(projectURL, ",")
		isHomepage := found && normalizedPythonURLLabel(label) == "homepage"
		if isHomepage {
			return pythonMetadataValue(address)
		}
	}
	return pythonMetadataValue(legacy)
}

func normalizedPythonURLLabel(label string) string {
	return strings.Map(func(char rune) rune {
		isPunctuation := strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", char)
		isWhitespace := strings.ContainsRune(" \t\n\r\v\f", char)
		shouldRemove := isPunctuation || isWhitespace
		if shouldRemove {
			return -1
		}
		return char
	}, strings.ToLower(label))
}

func pythonMetadataValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "UNKNOWN") {
		return ""
	}
	return value
}
