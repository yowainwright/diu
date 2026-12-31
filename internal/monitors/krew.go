package monitors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yowainwright/diu/internal/core"
)

const decodeReceipts = `
puts JSON.generate(JSON.parse(STDIN.read).map do |text|
  begin
    Psych.safe_load(text)
  rescue Psych::Exception
    nil
  end
end)
`

func NewKrewMonitor() Monitor {
	return &KrewMonitor{BaseMonitor: NewBaseMonitor(core.ToolKrew)}
}

func (m *KrewMonitor) Initialize(config *core.Config) error {
	if _, err := exec.LookPath("kubectl-krew"); err != nil {
		return fmt.Errorf("krew not found: %w", err)
	}
	return m.BaseMonitor.Initialize(config)
}

func (m *KrewMonitor) ParseCommand(cmd string, args []string) (*core.ExecutionRecord, error) {
	return newExecutionRecord(core.ToolKrew, cmd, args), nil
}

//nolint:legibility // Monitor interface requires this method name.
func (m *KrewMonitor) GetInstalledPackages() ([]*core.PackageInfo, error) {
	root, err := krewRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "receipts"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Krew receipts: %w", err)
	}
	packages, err := krewPackages(root, entries)
	enrichKrew(root, packages)
	return packages, err
}

func KrewExecutables() (map[string]*core.PackageInfo, error) {
	root, err := krewRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "receipts"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	packages, err := krewPackages(root, entries)
	if err != nil {
		return nil, err
	}
	return krewBinaryMap(root, packages), nil
}

func krewBinaryMap(root string, packages []*core.PackageInfo) map[string]*core.PackageInfo {
	binaries := make(map[string]*core.PackageInfo)
	for _, pkg := range packages {
		if pkg.Path == "" {
			continue
		}
		binary := *pkg
		name := krewExecutableName(pkg.Name)
		binary.Path = filepath.Join(root, "bin", name)
		binaries[name] = &binary
	}
	return binaries
}

func krewRoot() (string, error) {
	root := os.Getenv("KREW_ROOT")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find Krew home: %w", err)
		}
		root = filepath.Join(home, ".krew")
	}
	return filepath.Abs(root)
}

func krewPackages(root string, entries []os.DirEntry) ([]*core.PackageInfo, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve Krew root: %w", err)
	}
	var packages []*core.PackageInfo
	pluginName := regexp.MustCompile(`^[\w-]+$`)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".yaml")
		valid := entry.Type().IsRegular() && pluginName.MatchString(name)
		if !valid {
			return nil, fmt.Errorf("invalid Krew receipt: %s", entry.Name())
		}
		packages = append(packages, krewPackage(resolved, name))
	}
	return packages, nil
}

func krewPackage(root, name string) *core.PackageInfo {
	pkg := &core.PackageInfo{Name: name, Tool: core.ToolKrew}
	link := filepath.Join(root, "bin", krewExecutableName(name))
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return pkg
	}
	store := filepath.Join(root, "store", name)
	relative, err := filepath.Rel(store, target)
	if err != nil {
		return pkg
	}
	parts := strings.Split(relative, string(filepath.Separator))
	valid := filepath.IsLocal(relative) && len(parts) >= 2 && krewExecutableFile(target)
	if valid {
		pkg.Version = parts[0]
		pkg.Path = filepath.Join(store, pkg.Version)
	}
	return pkg
}

func krewExecutableName(name string) string {
	return "kubectl-" + strings.ReplaceAll(name, "-", "_")
}

func krewExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	isExecutable := info.Mode()&core.ExecutableModeMask != 0
	return info.Mode().IsRegular() && isExecutable
}

func enrichKrew(root string, packages []*core.PackageInfo) {
	yaml := make([]string, len(packages))
	hasYAML := false
	for i, pkg := range packages {
		path := filepath.Join("receipts", pkg.Name+".yaml")
		content := metadataFile(root, path)
		if json.Valid(content) {
			pkg.Description = krewSummary(pkg, content)
			continue
		}
		yaml[i] = string(content)
		hasYAML = hasYAML || len(content) > 0
	}
	if !hasYAML {
		return
	}
	applyKrewReceipts(packages, yaml)
}

func applyKrewReceipts(packages []*core.PackageInfo, yaml []string) {
	for i, record := range decodedReceipts(yaml) {
		if i >= len(packages) {
			return
		}
		if yaml[i] != "" {
			packages[i].Description = krewSummary(packages[i], record)
		}
	}
}

func decodedReceipts(receipts []string) []json.RawMessage {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	input, err := json.Marshal(receipts)
	if err != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, "ruby", "-rpsych", "-rjson", "-e", decodeReceipts)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	var records []json.RawMessage
	if json.Unmarshal(output, &records) != nil {
		return nil
	}
	return records
}

func krewSummary(pkg *core.PackageInfo, decodedJSON []byte) string {
	var receipt struct {
		Metadata struct{ Name string }
		Spec     struct{ Version, ShortDescription string }
	}
	if json.Unmarshal(decodedJSON, &receipt) != nil {
		return ""
	}
	current := pkg.Version != "" && pkg.Version == receipt.Spec.Version
	match := current && pkg.Name == receipt.Metadata.Name
	if !match {
		return ""
	}
	return receipt.Spec.ShortDescription
}
