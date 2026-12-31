package monitors

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/helpers"
)

type homebrewRuntimeDependency struct {
	FullName         string `json:"full_name"`
	DeclaredDirectly *bool  `json:"declared_directly"`
}

type homebrewCaskDependencies struct {
	Formula []string `json:"formula"`
	Cask    []string `json:"cask"`
}

const (
	homebrewCommandName = "brew"

	homebrewInfoCmd    = "info"
	homebrewInstalled  = "--installed"
	homebrewJSONV2Arg  = "--json=v2"
	homebrewListCmd    = "list"
	homebrewFormulaArg = "--formula"
	homebrewCaskArg    = "--cask"
	homebrewVersions   = "--versions"

	homebrewCaskTool = core.ToolHomebrewCask
)

type HomebrewMonitor struct {
	*BaseMonitor
}

func HomebrewRemovalInventory(config *core.Config) ([]*core.PackageInfo, error) {
	monitor := NewHomebrewMonitor().(*HomebrewMonitor)
	if err := monitor.Initialize(config); err != nil {
		return nil, err
	}
	packages, complete, err := monitor.inventory()
	if err != nil {
		return packages, err
	}
	if !complete {
		return packages, fmt.Errorf("incomplete Homebrew metadata")
	}
	return packages, nil
}

func NewHomebrewMonitor() Monitor {
	return &HomebrewMonitor{
		BaseMonitor: NewBaseMonitor(core.ToolHomebrew),
	}
}

func (m *HomebrewMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	record := newExecutionRecord(core.ToolHomebrew, cmd, args)
	if len(args) == 0 {
		return record, nil
	}
	subcommand := args[0]
	record.Metadata["subcommand"] = subcommand
	m.applyHomebrewSubcommand(record, subcommand, args)
	return record, nil
}

func (m *HomebrewMonitor) applyHomebrewSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "install", "uninstall", "remove", "rm", "upgrade", "reinstall":
		m.applyHomebrewPackageSubcommand(record, subcommand, args)
	default:
		applyHomebrewMetadataSubcommand(record, subcommand, args)
	}
}

func (m *HomebrewMonitor) applyHomebrewPackageSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "install":
		m.applyHomebrewInstall(record, args)
	case "uninstall", "remove", "rm":
		m.applyHomebrewUninstall(record, args)
	case "upgrade":
		m.applyHomebrewUpgrade(record, args)
	default:
		m.applyHomebrewReinstall(record, args)
	}
}

func applyHomebrewMetadataSubcommand(record *core.ExecutionRecord, subcommand string, args []string) {
	switch subcommand {
	case "tap":
		setHomebrewMetadataArg(record, "tap", args)
	case "untap":
		setHomebrewMetadataArg(record, "untap", args)
	case "list", "ls":
		record.Metadata["action"] = "list"
	case "search":
		setHomebrewSearchTerm(record, args)
	case "info":
		setHomebrewInfoPackage(record, args)
	case "services":
		setHomebrewServiceMetadata(record, args)
	}
}

func (m *HomebrewMonitor) applyHomebrewInstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = m.extractPackagesFromArgs(args[1:])
	if slices.Contains(args, "--cask") {
		record.Metadata["type"] = "cask"
		return
	}
	record.Metadata["type"] = "formula"
}

func (m *HomebrewMonitor) applyHomebrewUninstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = m.extractPackagesFromArgs(args[1:])
	record.Metadata["action"] = "uninstall"
	setHomebrewPackageType(record, args)
}

func (m *HomebrewMonitor) applyHomebrewUpgrade(record *core.ExecutionRecord, args []string) {
	setHomebrewPackageType(record, args)
	if homebrewUpgradesAll(args) {
		record.Metadata["upgrade_all"] = true
		return
	}
	record.PackagesAffected = m.extractPackagesFromArgs(args[1:])
}

func (m *HomebrewMonitor) applyHomebrewReinstall(record *core.ExecutionRecord, args []string) {
	record.PackagesAffected = m.extractPackagesFromArgs(args[1:])
	record.Metadata["action"] = "reinstall"
	setHomebrewPackageType(record, args)
}

func setHomebrewMetadataArg(record *core.ExecutionRecord, key string, args []string) {
	if len(args) <= 1 {
		return
	}
	record.Metadata[key] = args[1]
}

func setHomebrewSearchTerm(record *core.ExecutionRecord, args []string) {
	if len(args) <= 1 {
		return
	}
	record.Metadata["search_term"] = strings.Join(args[1:], " ")
}

func setHomebrewInfoPackage(record *core.ExecutionRecord, args []string) {
	if len(args) <= 1 {
		return
	}
	record.PackagesAffected = []string{args[1]}
}

func setHomebrewServiceMetadata(record *core.ExecutionRecord, args []string) {
	if len(args) <= 1 {
		return
	}
	record.Metadata["service_action"] = args[1]
	if len(args) > 2 {
		record.PackagesAffected = []string{args[2]}
	}
}

func homebrewUpgradesAll(args []string) bool {
	if len(args) <= 1 {
		return true
	}
	return strings.HasPrefix(args[1], "-")
}

func setHomebrewPackageType(record *core.ExecutionRecord, args []string) {
	if slices.Contains(args, "--cask") {
		record.Metadata["type"] = "cask"
		return
	}
	if slices.Contains(args, "--formula") {
		record.Metadata["type"] = "formula"
	}
}

func (m *HomebrewMonitor) extractPackagesFromArgs(args []string) []string {
	return helpers.Filter(args, func(arg string) bool {
		return !strings.HasPrefix(arg, "-")
	})
}

//nolint:legibility // Monitor interface requires this method name.
func (m *HomebrewMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	packages, _, err := m.inventory()
	return packages, err
}

func (m *HomebrewMonitor) inventory() ([]*core.PackageInfo, bool, error) {
	packages, listErr := m.installedPackageLists()
	if len(packages) == 0 {
		return packages, false, listErr
	}
	homebrew := m.config.Tools.Homebrew
	isFormulaOnly := listErr != nil || !homebrew.ShouldTrackCasks
	installed, err := m.installedInfo(isFormulaOnly)
	if err == nil {
		metadata := append(installed.formulaPackages(), installed.caskPackages()...)
		enrichHomebrewPackages(packages, metadata)
	}
	complete := err == nil && installed.hasDirectness()
	return packages, complete, listErr
}

func enrichHomebrewPackages(packages, metadata []*core.PackageInfo) {
	byKey := make(map[string]*core.PackageInfo, len(metadata))
	for _, pkg := range metadata {
		byKey[pkg.Tool+"/"+pkg.Name] = pkg
	}
	for _, pkg := range packages {
		detail := byKey[pkg.Tool+"/"+pkg.Name]
		if detail == nil {
			continue
		}
		pkg.Description = detail.Description
		pkg.Homepage = detail.Homepage
		if pkg.Version == detail.Version {
			pkg.InstallDate = detail.InstallDate
			pkg.Dependencies = detail.Dependencies
		}
	}
}

func (m *HomebrewMonitor) installedPackageLists() ([]*core.PackageInfo, error) {
	packages, err := m.formulae()
	if err != nil {
		return nil, err
	}
	homebrew := m.config.Tools.Homebrew
	if homebrew.ShouldTrackCasks {
		casks, err := m.casks()
		if err != nil {
			return packages, err
		}
		packages = append(packages, casks...)
	}
	return packages, nil
}

func (m *HomebrewMonitor) formulae() ([]*core.PackageInfo, error) {
	cmd := exec.Command(homebrewCommandName, homebrewListCmd, homebrewFormulaArg, homebrewVersions)
	return m.listPackages(cmd, core.ToolHomebrew)
}

func (m *HomebrewMonitor) casks() ([]*core.PackageInfo, error) {
	cmd := exec.Command(homebrewCommandName, homebrewListCmd, homebrewCaskArg, homebrewVersions)
	return m.listPackages(cmd, homebrewCaskTool)
}

func (m *HomebrewMonitor) listPackages(cmd *exec.Cmd, tool string) ([]*core.PackageInfo, error) {
	if _, err := exec.LookPath(homebrewCommandName); err != nil {
		return nil, fmt.Errorf("brew not found: %w", err)
	}
	output, err := managerOutput(nil, homebrewCommandName, cmd.Args[1:]...)
	if err != nil {
		return nil, fmt.Errorf("failed to list Homebrew packages: %w", err)
	}
	packages, err := parseHomebrewPackageList(output, tool)
	if len(packages) > 0 {
		locateHomebrewPackages(packages, tool)
	}
	return packages, err
}

func parseHomebrewPackageList(output []byte, tool string) ([]*core.PackageInfo, error) {
	return helpers.ScanLines(bytes.NewReader(output), func(line string) (*core.PackageInfo, bool) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			return nil, false
		}
		version := ""
		if len(fields) > 1 {
			version = fields[len(fields)-1]
		}
		pkg := &core.PackageInfo{Name: fields[0], Version: version, Tool: tool}
		return pkg, true
	})
}

type homebrewInstalledInfo struct {
	Formulae []homebrewFormula `json:"formulae"`
	Casks    []homebrewCask    `json:"casks"`
}

type homebrewFormula struct {
	Name        string                 `json:"name"`
	Description string                 `json:"desc"`
	Homepage    string                 `json:"homepage"`
	Installed   []homebrewInstallation `json:"installed"`
}

type homebrewInstallation struct {
	Version             string                      `json:"version"`
	Time                int64                       `json:"time"`
	RuntimeDependencies []homebrewRuntimeDependency `json:"runtime_dependencies"`
}

type homebrewCask struct {
	Token         string                    `json:"token"`
	Version       string                    `json:"version"`
	Installed     string                    `json:"installed"`
	Description   string                    `json:"desc"`
	Homepage      string                    `json:"homepage"`
	InstalledTime int64                     `json:"installed_time"`
	DependsOn     *homebrewCaskDependencies `json:"depends_on"`
}

func (m *HomebrewMonitor) installedInfo(isFormulaOnly bool) (*homebrewInstalledInfo, error) {
	if _, err := exec.LookPath(homebrewCommandName); err != nil {
		return nil, fmt.Errorf("brew not found: %w", err)
	}

	args := []string{homebrewInfoCmd, homebrewJSONV2Arg, homebrewInstalled}
	if isFormulaOnly {
		args = append(args, homebrewFormulaArg)
	}
	output, err := managerOutput(nil, homebrewCommandName, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list installed Homebrew packages: %w", err)
	}

	var installed homebrewInstalledInfo
	if err := json.Unmarshal(output, &installed); err != nil {
		return nil, fmt.Errorf("failed to parse installed Homebrew packages: %w", err)
	}
	return &installed, nil
}

func (i *homebrewInstalledInfo) formulaPackages() []*core.PackageInfo {
	return helpers.Map(i.Formulae, func(formula homebrewFormula) *core.PackageInfo {
		return formula.packageInfo()
	})
}

func (f homebrewFormula) packageInfo() *core.PackageInfo {
	pkg := &core.PackageInfo{
		Name: f.Name, Tool: core.ToolHomebrew,
		Description: f.Description, Homepage: f.Homepage,
	}
	installed, exists := latestHomebrewInstallation(f.Installed)
	if exists {
		pkg.Version = installed.Version
		pkg.InstallDate = time.Unix(installed.Time, 0)
		pkg.Dependencies = installed.dependencies()
	}
	return pkg
}

func (i homebrewInstallation) dependencies() []string {
	names := make([]string, 0, len(i.RuntimeDependencies))
	uncertain := i.RuntimeDependencies == nil
	for _, dependency := range i.RuntimeDependencies {
		if uncertainDependency(dependency) {
			uncertain = true
			continue
		}
		if *dependency.DeclaredDirectly {
			names = append(names, dependency.FullName)
		}
	}
	unknown := uncertain && len(names) == 0
	if unknown {
		return nil
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func latestHomebrewInstallation(installed []homebrewInstallation) (homebrewInstallation, bool) {
	if len(installed) == 0 {
		return homebrewInstallation{}, false
	}
	latest := installed[0]
	for _, candidate := range installed[1:] {
		if candidate.Time > latest.Time {
			latest = candidate
		}
	}
	return latest, true
}

func (i *homebrewInstalledInfo) caskPackages() []*core.PackageInfo {
	return helpers.Map(i.Casks, func(cask homebrewCask) *core.PackageInfo {
		return cask.packageInfo()
	})
}

func (c homebrewCask) packageInfo() *core.PackageInfo {
	pkg := &core.PackageInfo{
		Name: c.Token, Version: c.Version, Tool: homebrewCaskTool,
		Description: c.Description, Homepage: c.Homepage,
		Dependencies: c.dependencies(),
	}
	if c.Installed != "" {
		pkg.Version = c.Installed
	}
	if c.InstalledTime > 0 {
		pkg.InstallDate = time.Unix(c.InstalledTime, 0)
	}
	return pkg
}

func (c homebrewCask) dependencies() []string {
	knownVersions := c.Installed != "" && c.Version != ""
	versionMismatch := knownVersions && c.Installed != c.Version
	if versionMismatch {
		return nil
	}
	return c.DependsOn.dependencies()
}

func (d *homebrewCaskDependencies) dependencies() []string {
	if d == nil {
		return nil
	}
	names := make([]string, 0, len(d.Formula)+len(d.Cask))
	for _, name := range d.Formula {
		names = append(names, core.ToolHomebrew+"/"+name)
	}
	for _, name := range d.Cask {
		names = append(names, homebrewCaskTool+"/"+name)
	}
	return names
}

func locateHomebrewPackages(packages []*core.PackageInfo, tool string) {
	arg := "--cellar"
	if tool == homebrewCaskTool {
		arg = "--caskroom"
	}
	output, err := managerOutput(nil, homebrewCommandName, arg)
	if err != nil {
		return
	}
	root := strings.TrimSpace(string(output))
	if !filepath.IsAbs(root) {
		return
	}
	for _, pkg := range packages {
		pkg.Path = installedPath(root, filepath.Base(pkg.Name))
	}
}

func (i *homebrewInstalledInfo) hasDirectness() bool {
	for _, formula := range i.Formulae {
		if len(formula.Installed) != 1 {
			return false
		}
		if slices.ContainsFunc(formula.Installed[0].RuntimeDependencies, uncertainDependency) {
			return false
		}
	}
	return true
}

func uncertainDependency(dep homebrewRuntimeDependency) bool {
	unknown := dep.DeclaredDirectly == nil || dep.FullName == ""
	return unknown
}
