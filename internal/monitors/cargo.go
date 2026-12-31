package monitors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yowainwright/diu/internal/core"
)

type cargoReceipt struct {
	Installs map[string]struct{ Bins []string }
}

const cratesSource = "registry+https://github.com/rust-lang/crates.io-index"

func NewCargoMonitor() Monitor {
	return &CargoMonitor{BaseMonitor: NewBaseMonitor(core.ToolCargo)}
}

func (m *CargoMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath(core.ToolCargo); err != nil {
		return fmt.Errorf("cargo not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *CargoMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	return newExecutionRecord(core.ToolCargo, cmd, args), nil
}

//nolint:legibility // Monitor interface requires this method name.
func (m *CargoMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	binaries, err := CargoExecutables("")
	packages := cargoPackages(binaries)
	for _, pkg := range packages {
		pkg.Description = cachedCargoSummary(pkg)
	}
	return packages, err
}

func cargoPackages(binaries map[string]*core.PackageInfo) []*core.PackageInfo {
	var packages []*core.PackageInfo
	seen := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(binaries)) {
		pkg := binaries[name]
		if !seen[pkg.Name] {
			packages = append(packages, pkg)
			seen[pkg.Name] = true
		}
	}
	return packages
}

func CargoExecutables(root string) (map[string]*core.PackageInfo, error) {
	if root == "" {
		root = os.Getenv("CARGO_INSTALL_ROOT")
	}
	if root != "" {
		return readCargoExecutables(root)
	}
	configured, configuredErr := readCargoExecutables("")
	binaries, rootsErr := readCargoRoots()
	mergeCargoInventory(binaries, configured)
	return binaries, errors.Join(configuredErr, rootsErr)
}

func readCargoExecutables(root string) (map[string]*core.PackageInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "cargo", "install", "--list")
	if root != "" {
		command.Env = append(os.Environ(), "CARGO_INSTALL_ROOT="+root)
	}
	output, err := command.Output()
	if err != nil {
		return nil, globalPackageListError(core.ToolCargo, err)
	}
	return parseCargoExecutables(string(output), root)
}

func parseCargoExecutables(output, root string) (map[string]*core.PackageInfo, error) {
	inventory := cargoInventory{binaries: make(map[string]*core.PackageInfo)}
	for line := range strings.Lines(output) {
		if err := inventory.addLine(strings.TrimRight(line, "\r\n"), root); err != nil {
			return nil, err
		}
	}
	if err := inventory.finishPackage(); err != nil {
		return nil, err
	}
	return inventory.binaries, nil
}

func (i *cargoInventory) addLine(line, root string) error {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if strings.HasPrefix(line, "    ") {
		return i.addBinary(strings.TrimSpace(line), root)
	}
	if err := i.finishPackage(); err != nil {
		return err
	}
	pkg, err := parseCargoHeader(line)
	i.current, i.hasBins = pkg, false
	return err
}

func (i *cargoInventory) finishPackage() error {
	if i.current == nil {
		return nil
	}
	if !i.hasBins {
		return fmt.Errorf("cargo package %q has no binaries", i.current.Name)
	}
	return nil
}

func parseCargoHeader(line string) (*core.PackageInfo, error) {
	fields := strings.Fields(strings.TrimSuffix(line, ":"))
	validHeader := len(fields) >= 2 && strings.HasSuffix(line, ":")
	if !validHeader {
		return nil, fmt.Errorf("invalid cargo package: %q", line)
	}
	name, version := fields[0], strings.TrimPrefix(fields[1], "v")
	hasVersion := strings.HasPrefix(fields[1], "v") && validCargoVersion(version)
	validPackage := validCargoName(name) && hasVersion
	if !validPackage {
		return nil, fmt.Errorf("invalid cargo package: %q", line)
	}
	return &core.PackageInfo{Name: name, Version: version, Tool: core.ToolCargo}, nil
}

func (i *cargoInventory) addBinary(name, root string) error {
	isNewBinary := validCargoName(name) && i.binaries[name] == nil
	validBinary := i.current != nil && isNewBinary
	if !validBinary {
		return fmt.Errorf("invalid cargo binary: %q", name)
	}
	pkg := *i.current
	if root != "" {
		path := filepath.Join(root, "bin", name)
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		pkg.Path = absolute
	}
	i.binaries[name], i.hasBins = &pkg, true
	return nil
}

func validCargoName(name string) bool {
	valid, _ := regexp.MatchString(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`, name)
	return valid
}

func validCargoVersion(version string) bool {
	valid, _ := regexp.MatchString(`^[0-9]+\.[0-9]+\.[0-9]+([+-][0-9A-Za-z.-]+)*$`, version)
	return valid
}

func readCargoRoots() (map[string]*core.PackageInfo, error) {
	binaries := make(map[string]*core.PackageInfo)
	var failures []error
	for _, root := range cargoInstallRoots() {
		installed, err := readCargoExecutables(root)
		if err != nil {
			failures = append(failures, fmt.Errorf("cargo root %q: %w", root, err))
			continue
		}
		mergeCargoInventory(binaries, installed)
	}
	return binaries, errors.Join(failures...)
}

func mergeCargoInventory(binaries, installed map[string]*core.PackageInfo) {
	seen := make(map[string]bool)
	for _, pkg := range binaries {
		seen[pkg.Name] = true
	}
	for name, pkg := range installed {
		isNew := !seen[pkg.Name] && binaries[name] == nil
		if isNew {
			binaries[name] = pkg
		}
	}
}

func cargoInstallRoots() []string {
	var roots []string
	paths := filepath.SplitList(os.Getenv("PATH"))
	for _, dir := range paths {
		isAbsoluteBin := filepath.IsAbs(dir) && filepath.Base(dir) == "bin"
		if isAbsoluteBin {
			roots = append(roots, filepath.Dir(dir))
		}
	}
	home := os.Getenv("CARGO_HOME")
	if home == "" {
		userHome, _ := os.UserHomeDir()
		home = filepath.Join(userHome, ".cargo")
	}
	return existingCargoRoots(append(roots, home))
}

func existingCargoRoots(candidates []string) []string {
	var roots []string
	seen := make(map[string]bool)
	for _, root := range candidates {
		isInstalledRoot := !seen[root] && cargoRootHasReceipt(root)
		if isInstalledRoot {
			roots = append(roots, root)
			seen[root] = true
		}
	}
	return roots
}

func cargoRootHasReceipt(root string) bool {
	directory, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer func() { _ = directory.Close() }()
	for _, name := range []string{".crates.toml", ".crates2.json"} {
		info, err := directory.Stat(name)
		hasReceipt := err == nil && info.Mode().IsRegular()
		if hasReceipt {
			return true
		}
	}
	return false
}

func cachedCargoSummary(pkg *core.PackageInfo) string {
	if !cratesReceipt(pkg) {
		return ""
	}
	manifest := crateManifest(pkg)

	if manifest == "" {
		return ""
	}
	data, err := managerOutput(nil, "cargo", "metadata", "--format-version", "1", "--no-deps", "--frozen", "--manifest-path", manifest)
	if err != nil {
		return ""
	}
	return cargoSummary(pkg, data)
}

func cratesReceipt(pkg *core.PackageInfo) bool {
	root := filepath.Dir(filepath.Dir(pkg.Path))
	var receipt cargoReceipt
	if json.Unmarshal(metadataFile(root, ".crates2.json"), &receipt) != nil {
		return false
	}
	prefix := pkg.Name + " " + pkg.Version + " ("
	found := false
	for key, item := range receipt.Installs {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if key != prefix+cratesSource+")" {
			return false
		}
		found = slices.Contains(item.Bins, filepath.Base(pkg.Path))
	}
	return found
}

func cargoSummary(pkg *core.PackageInfo, metadata []byte) string {
	var report struct {
		Packages []struct{ Name, Version, Description, Source string }
	}
	if json.Unmarshal(metadata, &report) != nil {
		return ""
	}
	if len(report.Packages) != 1 {
		return ""
	}
	item := report.Packages[0]
	sourceMatches := item.Source == "" || item.Source == cratesSource
	match := item.Name == pkg.Name && item.Version == pkg.Version && sourceMatches
	if !match {
		return ""
	}
	return item.Description
}

func crateManifest(pkg *core.PackageInfo) string {
	home := os.Getenv("CARGO_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".cargo")
	}
	var manifest string
	for _, registry := range []string{"index.crates.io-1949cf8c6b5b557f", "github.com-1ecc6299db9ec823", "index.crates.io-6f17d22bba15001f"} {
		name := filepath.Join("registry", "src", registry, pkg.Name+"-"+pkg.Version, "Cargo.toml")
		if len(metadataFile(home, name)) == 0 {
			continue
		}
		if manifest != "" {
			return ""
		}
		manifest = installedPath(home, name)
	}
	return manifest
}
