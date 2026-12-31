package monitors

import (
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"go/doc"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yowainwright/diu/internal/core"
)

type GoMonitor struct {
	*BaseMonitor
	goPath string
	goBin  string
}

func NewGoMonitor() Monitor {
	return &GoMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolGo),
	}
}

func (m *GoMonitor) Initialize(config *core.Config) error {
	if err := m.BaseMonitor.Initialize(config); err != nil {
		return err
	}
	m.goPath = goPath(config)
	m.goBin = goBin(config, m.goPath)
	return nil
}

func goPath(config *core.Config) string {
	path := config.Tools.Go.GoPath
	if path == "" {
		path = os.Getenv("GOPATH")
	}
	if path == "" {
		homeDir, _ := os.UserHomeDir()
		path = filepath.Join(homeDir, "go")
	}
	return path
}

func goBin(config *core.Config, path string) string {
	bin := config.Tools.Go.GoBin
	if bin == "" {
		bin = os.Getenv("GOBIN")
	}
	if bin == "" {
		bin = filepath.Join(path, "bin")
	}
	return bin
}

func (m *GoMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	record := newExecutionRecord(core.ToolGo, cmd, args)
	if len(args) == 0 {
		return record, nil
	}
	subcommand := args[0]
	record.Metadata["subcommand"] = subcommand
	m.applyGoSubcommand(record, subcommand, args)
	return record, nil
}

func (m *GoMonitor) applyGoSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "get":
		m.applyGoGet(record, args)
	case "install":
		m.applyGoInstall(record, args)
	case "mod":
		applyGoModMetadata(record, args)
	default:
		m.applyGoToolSubcommand(record, subcommand, args)
	}
}

func (m *GoMonitor) applyGoToolSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "build":
		m.applyGoBuild(record, args)
	case "run":
		applyGoRun(record, args)
	case "test":
		m.applyGoTest(record, args)
	case "fmt", "vet":
		applyGoSimpleAction(record, subcommand)
	case "list":
		applyGoList(record, args)
	case "clean":
		applyGoClean(record, args)
	case "env", "version":
		applyGoSimpleAction(record, subcommand)
	}
}

func applyGoSimpleAction(record *core.ExecutionRecord, action string) {
	record.Metadata["action"] = action
}

func (m *GoMonitor) applyGoGet(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = m.extractGoPackages(args[1:])
	record.Metadata["action"] = "get"
	if slices.Contains(args, "-u") {
		record.Metadata["update"] = true
	}
}

func (m *GoMonitor) applyGoInstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = m.extractGoPackages(args[1:])
	record.Metadata["action"] = "install"
}

func (m *GoMonitor) applyGoBuild(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "build"
	if output := m.extractOutputFlag(args); output != "" {
		record.Metadata["output"] = output
	}
}

func applyGoRun(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "run"
	hasFileArg := len(args) > 1
	isGoFile := hasFileArg && strings.HasSuffix(args[1], ".go")
	if isGoFile {
		record.Metadata["file"] = args[1]
	}
}

func (m *GoMonitor) applyGoTest(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "test"
	packages := m.extractGoPackages(args[1:])
	if len(packages) > 0 {
		record.PackagesAffected = packages
	}
}

func applyGoList(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "list"
	if slices.Contains(args, "-m") {
		record.Metadata["modules"] = true
	}
}

func applyGoClean(record *core.ExecutionRecord, args []string) {
	record.Metadata["action"] = "clean"
	if slices.Contains(args, "-modcache") {
		record.Metadata["modcache"] = true
	}
}

func applyGoModMetadata(record *core.ExecutionRecord, args []string) {
	if len(args) <= 1 {
		return
	}
	modCmd := args[1]
	record.Metadata["mod_command"] = modCmd
	switch modCmd {
	case "download":
		record.Metadata["action"] = "mod_download"
	case "tidy":
		record.Metadata["action"] = "mod_tidy"
	case "vendor":
		record.Metadata["action"] = "mod_vendor"
	case "init":
		recordGoModule(record, args)
	}
}

func recordGoModule(record *core.ExecutionRecord, args []string) {
	if len(args) > 2 {
		record.Metadata["module"] = args[2]
	}
}

func (m *GoMonitor) extractGoPackages(args []string) []string {
	var packages []string
	for _, arg := range args {
		switch arg {
		case ".", "./...", "...":
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		packages = append(packages, arg)
	}
	return packages
}

func (m *GoMonitor) extractOutputFlag(args []string) string {
	for i, arg := range args {
		hasOutputFlag := arg == "-o"
		hasValue := i+1 < len(args)
		hasOutputValue := hasOutputFlag && hasValue
		if hasOutputValue {
			return args[i+1]
		}
		if strings.HasPrefix(arg, "-o=") {
			return strings.TrimPrefix(arg, "-o=")
		}
	}
	return ""
}

//nolint:legibility // Monitor interface requires this method name.
func (m *GoMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	return m.binaries()
}

func (m *GoMonitor) binaries() ([]*core.PackageInfo, error) {
	entries, err := m.goBinEntries()
	if err != nil {
		return nil, err
	}
	return m.goBinaryPackages(entries), nil
}

func (m *GoMonitor) goBinEntries() ([]os.DirEntry, error) {
	if m.goBin == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(m.goBin)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read GOBIN: %w", err)
	}
	return entries, nil
}

func (m *GoMonitor) goBinaryPackages(entries []os.DirEntry) []*core.PackageInfo {
	var packages []*core.PackageInfo
	for _, entry := range entries {
		pkg, ok := m.goBinaryPackage(entry)
		if !ok {
			continue
		}
		packages = append(packages, pkg)
	}
	return packages
}

func (m *GoMonitor) goBinaryPackage(entry os.DirEntry) (*core.PackageInfo, bool) {
	if entry.IsDir() {
		return nil, false
	}
	info, err := entry.Info()
	if err != nil {
		return nil, false
	}
	if info.Mode()&core.ExecutableModeMask == 0 {
		return nil, false
	}
	pkg := m.newGoBinaryPackage(entry.Name(), info)
	m.addGoBinaryVersion(pkg)
	return pkg, true
}

func (m *GoMonitor) newGoBinaryPackage(name string, info os.FileInfo) *core.PackageInfo {
	return &core.PackageInfo{
		Name:        name,
		Tool:        core.ToolGoBinary,
		InstallDate: info.ModTime(),
		Path:        filepath.Join(m.goBin, name),
		SizeBytes:   info.Size(),
		ModifiedAt:  info.ModTime().UnixNano(),
	}
}

func (m *GoMonitor) addGoBinaryVersion(pkg *core.PackageInfo) {
	info, err := buildinfo.ReadFile(pkg.Path)
	if err != nil {
		return
	}
	version, err := binaryVersion(info)
	if err != nil {
		return
	}
	pkg.Version = version
	if info.Main.Replace != nil {
		return
	}
	pkg.Description = goCommandSummary(info, cachedGoModule(info))
}

func binaryVersion(info *buildinfo.BuildInfo) (string, error) {
	version := strings.TrimSpace(info.Main.Version)
	hasVersion := version != ""
	isReleasedVersion := version != "(devel)"
	validVersion := hasVersion && isReleasedVersion
	if !validVersion {
		return "", fmt.Errorf("version not found")
	}
	return version, nil
}

func cachedGoModule(info *buildinfo.BuildInfo) string {
	module := info.Main
	if strings.HasPrefix(module.Path, "-") {
		return ""
	}
	env := []string{"GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOSUMDB=off", "GONOPROXY=none"}
	output, err := managerOutput(env, "go", "list", "-m", "-json", module.Path+"@"+module.Version)
	if err != nil {
		return ""
	}
	return matchingModuleDir(info, output)
}

func matchingModuleDir(info *buildinfo.BuildInfo, output []byte) string {
	module := info.Main
	var found struct {
		Path, Version, Dir string
		Replace            json.RawMessage
	}
	if json.Unmarshal(output, &found) != nil {
		return ""
	}
	identity := found.Path == module.Path && found.Version == module.Version
	match := identity && found.Replace == nil
	if !match {
		return ""
	}
	return found.Dir
}

func goCommandSummary(info *buildinfo.BuildInfo, moduleDir string) string {
	if !filepath.IsAbs(moduleDir) {
		return ""
	}
	rel, ok := strings.CutPrefix(info.Path+"/", info.Main.Path+"/")
	if !ok {
		return ""
	}
	dir := installedPath(moduleDir, rel)
	return commandSourceSummary(dir)
}

func commandSourceSummary(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		source := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
		if !source {
			continue
		}
		text := goFileSummary(dir, name)
		if text != "" {
			return text
		}
	}
	return ""
}

func goFileSummary(dir, name string) string {
	data := metadataFile(dir, name)
	if len(data) == 0 {
		return ""
	}
	mode := parser.ParseComments | parser.PackageClauseOnly
	file, err := parser.ParseFile(token.NewFileSet(), name, data, mode)
	if err != nil {
		return ""
	}
	if file.Name.Name != "main" {
		return ""
	}
	var pkg doc.Package
	return pkg.Synopsis(file.Doc.Text())
}
