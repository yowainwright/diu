package monitors

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yowainwright/diu/internal/core"
)

func TestInitializeCargoRejectsMissingCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := NewCargoMonitor().Initialize(core.DefaultConfig()); err == nil {
		t.Fatal("missing Cargo was accepted")
	}
}

func TestParseCommandCargoPreservesArguments(t *testing.T) {
	monitor := NewCargoMonitor()
	record, err := monitor.ParseCommand("cargo", []string{"install", "ripgrep"})
	if err != nil {
		t.Fatal(err)
	}
	hasIdentity := record.Tool == core.ToolCargo && record.Command == "cargo"
	hasArguments := slices.Equal(record.Args, []string{"install", "ripgrep"})
	validRecord := hasIdentity && hasArguments && len(record.PackagesAffected) == 0
	if !validRecord {
		t.Fatalf("submitted install inferred package changes: %#v", record)
	}
}

func TestGetInstalledPackagesCargo(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CARGO_INSTALL_ROOT", root)
	prependFakeCommand(t, "cargo", "#!/bin/sh\nprintf 'ripgrep v14.1.1:\\n    rg\\ncli-tools v1.2.3 (/source/tools):\\n    tool-one\\n    tool-two\\n'\n")
	monitor, err := NewMonitor("cargo")
	if err != nil {
		t.Fatal(err)
	}
	if err := monitor.Initialize(core.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	packages, err := monitor.GetInstalledPackages()
	if err != nil {
		t.Fatal(err)
	}
	assertCargoPackages(t, packages, root)
}

func assertCargoPackages(t *testing.T, packages []*core.PackageInfo, root string) {
	t.Helper()
	if len(packages) != 2 {
		t.Fatalf("packages = %#v, want two crates", packages)
	}
	want := map[string]string{"cli-tools": "1.2.3", "ripgrep": "14.1.1"}
	for _, pkg := range packages {
		validPackage := pkg.Tool == "cargo" && pkg.Version == want[pkg.Name]
		if !validPackage {
			t.Fatalf("unexpected package: %#v", pkg)
		}
	}
	if packages[0].Path != filepath.Join(root, "bin", "rg") {
		t.Fatalf("ripgrep path = %q", packages[0].Path)
	}
}

func TestGetInstalledPackagesCargoPreservesPartialInventory(t *testing.T) {
	healthy := partialCargoRootsFixture(t, "second")
	packages, err := NewCargoMonitor().GetInstalledPackages()
	assertPartialCargoError(t, err)
	if len(packages) != 1 {
		t.Fatalf("healthy inventory lost: %#v", packages)
	}
	if packages[0].Path != filepath.Join(healthy, "bin", "rg") {
		t.Fatalf("healthy inventory root changed: %#v", packages[0])
	}
}

func TestCargoExecutablesResolvesInstallRoots(t *testing.T) {
	host := t.TempDir()
	writeFakeCommand(t, host, ".crates.toml", "[v1]\n")
	t.Setenv("PATH", filepath.Join(host, "bin"))
	for _, kind := range []string{"default", "cargo_home", "config"} {
		t.Run(kind, func(t *testing.T) {
			root := cargoRootFixture(t, kind)
			binaries, err := CargoExecutables("")
			if err != nil {
				t.Fatal(err)
			}
			if binaries["rg"].Path != filepath.Join(root, "bin", "rg") {
				t.Fatalf("binary = %#v, want root %q", binaries["rg"], root)
			}
		})
	}
}

func cargoRootFixture(t *testing.T, kind string) string {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CARGO_HOME", "")
	t.Setenv("CARGO_INSTALL_ROOT", "")
	root := filepath.Join(home, ".cargo")
	root = cargoFixtureRoot(t, kind, root)
	if err := os.MkdirAll(root, core.OwnerDirectoryMode); err != nil {
		t.Fatal(err)
	}
	writeFakeCommand(t, root, ".crates.toml", "[v1]\n")
	prependFakeCommand(t, "cargo", "#!/bin/sh\nprintf 'ripgrep v14.1.1:\\n    rg\\n'\n")
	return root
}

func cargoFixtureRoot(t *testing.T, kind, root string) string {
	t.Helper()
	if kind != "default" {
		root = t.TempDir()
		t.Setenv("CARGO_HOME", root)
	}
	if kind == "config" {
		root = t.TempDir()
		t.Setenv("PATH", filepath.Join(root, "bin")+":"+os.Getenv("PATH"))
	}
	return root
}

func TestCargoExecutablesKeepsInventoryFromFirstRoot(t *testing.T) {
	first := cargoRootFixture(t, "config")
	second := t.TempDir()
	writeFakeCommand(t, second, ".crates.toml", "[v1]\n")
	t.Setenv("CARGO_HOME", second)
	t.Setenv("DIU_FIRST_ROOT", first)
	prependFakeCommand(t, "cargo", cargoMultipleRootsScript)
	binaries, err := CargoExecutables("")
	if err != nil {
		t.Fatal(err)
	}
	assertCargoFirstRoot(t, binaries, first)
}

func assertCargoFirstRoot(t *testing.T, binaries map[string]*core.PackageInfo, root string) {
	t.Helper()
	for _, name := range []string{"rg", "first-only"} {
		pkg := binaries[name]
		valid := pkg != nil && pkg.Path == filepath.Join(root, "bin", name)
		if !valid {
			t.Fatalf("%s = %#v, want first-root inventory", name, pkg)
		}
	}
	if binaries["second-only"] != nil {
		t.Fatal("merged binaries from another installation of the same crate")
	}
}

const cargoMultipleRootsScript = `#!/bin/sh
printf 'ripgrep v14.1.1:\n    rg\n'
if [ "$CARGO_INSTALL_ROOT" = "$DIU_FIRST_ROOT" ]; then
    printf '    first-only\n'
else
    printf '    second-only\n'
fi
`

func TestCargoExecutablesPreservesHealthyRootsAfterFailure(t *testing.T) {
	for _, failed := range []string{"first", "second", "configured"} {
		t.Run(failed, func(t *testing.T) {
			healthy := partialCargoRootsFixture(t, failed)
			binaries, err := CargoExecutables("")
			assertPartialCargoError(t, err)
			pkg := binaries["rg"]
			valid := pkg != nil && pkg.Path == filepath.Join(healthy, "bin", "rg")
			if !valid {
				t.Fatalf("healthy root lost: %#v", binaries)
			}
		})
	}
}

func partialCargoRootsFixture(t *testing.T, failed string) string {
	t.Helper()
	first := cargoRootFixture(t, "config")
	second := t.TempDir()
	writeFakeCommand(t, second, ".crates.toml", "[v1]\n")
	t.Setenv("CARGO_HOME", second)
	healthy, broken := first, second
	if failed == "first" {
		healthy, broken = second, first
	}
	if failed == "configured" {
		broken = "configured"
	}
	t.Setenv("DIU_FAILED_CARGO_ROOT", broken)
	prependFakeCommand(t, "cargo", partialCargoRootsScript)
	return healthy
}

func assertPartialCargoError(t *testing.T, err error) {
	t.Helper()
	hasError := err != nil && strings.Contains(err.Error(), "inventory failed")
	if !hasError {
		t.Fatalf("partial scan error = %v", err)
	}
}

const partialCargoRootsScript = `#!/bin/sh
if [ "${CARGO_INSTALL_ROOT:-configured}" = "$DIU_FAILED_CARGO_ROOT" ]; then
    printf 'inventory failed\n' >&2
    exit 1
fi
printf 'ripgrep v14.1.1:\n    rg\n'
`

func TestGetInstalledPackagesCargoRejectsMalformedInventory(t *testing.T) {
	for _, output := range []string{
		"garbage", "    orphan\n", "crate v1.0.0:\n", "crate v1.0.0\n    bin\n",
		"crate vbanana:\n    bin\n", "crate v1.0.0:\n    ../bin\n",
		"crate v1.0.0:\n    bin\n    bin\n",
	} {
		t.Run(strings.ReplaceAll(output, "\n", "_"), func(t *testing.T) {
			t.Setenv("DIU_CARGO_OUTPUT", output)
			prependFakeCommand(t, "cargo", "#!/bin/sh\nprintf '%s' \"$DIU_CARGO_OUTPUT\"\n")
			if _, err := NewCargoMonitor().GetInstalledPackages(); err == nil {
				t.Fatal("malformed inventory was accepted")
			}
		})
	}
}

func TestGetInstalledPackagesCargoHandlesEmptyAndFailedInventory(t *testing.T) {
	prependFakeCommand(t, "cargo", "#!/bin/sh\nexit 0\n")
	packages, err := NewCargoMonitor().GetInstalledPackages()
	hasEmptyInventory := err == nil && len(packages) == 0
	if !hasEmptyInventory {
		t.Fatalf("empty inventory = %v, %v", packages, err)
	}
	prependFakeCommand(t, "cargo", "#!/bin/sh\nprintf 'inventory failed' >&2\nexit 1\n")
	_, err = NewCargoMonitor().GetInstalledPackages()
	hasErrorDetail := err != nil && strings.Contains(err.Error(), "inventory failed")
	if !hasErrorDetail {
		t.Fatalf("missing Cargo error detail: %v", err)
	}
}

func TestCargoExecutablesKeepsRootOutOfArguments(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root ; $(touch injected)")
	t.Setenv("DIU_EXPECTED_CARGO_ROOT", root)
	prependFakeCommand(t, "cargo", `#!/bin/sh
[ "$#" -eq 2 ] && [ "$1" = install ] && [ "$2" = --list ] || exit 1
[ "$CARGO_INSTALL_ROOT" = "$DIU_EXPECTED_CARGO_ROOT" ] || exit 2
printf 'ripgrep v14.1.1:\n    rg\n'
`)
	binaries, err := CargoExecutables(root)
	if err != nil {
		t.Fatal(err)
	}
	if binaries["rg"].Path != filepath.Join(root, "bin", "rg") {
		t.Fatalf("unexpected root: %#v", binaries["rg"])
	}
}

func TestCargoExecutablesRejectsReceiptOutsideRoot(t *testing.T) {
	root := cargoRootFixture(t, "config")
	outside := filepath.Join(t.TempDir(), "receipt")
	writeFakeCommand(t, filepath.Dir(outside), filepath.Base(outside), "[v1]\n")
	if err := os.Remove(filepath.Join(root, ".crates.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".crates.toml")); err != nil {
		t.Fatal(err)
	}
	binaries, err := CargoExecutables("")
	if err != nil {
		t.Fatal(err)
	}
	if binaries["rg"].Path != "" {
		t.Fatalf("escaped receipt accepted: %#v", binaries["rg"])
	}
}

func TestCargoSummary(t *testing.T) {
	cargoSummaryFixture(t)
	prependFakeCommand(t, "cargo", `#!/bin/sh
if [ "$1" = metadata ]; then
 echo '{"packages":[{"name":"ripgrep","version":"1.0.0","description":"Search files"}]}'
else
 printf 'ripgrep v1.0.0:\n    rg\n'
fi
`)
	pkgs, err := NewCargoMonitor().GetInstalledPackages()
	if err != nil {
		t.Fatal(err)
	}
	if pkgs[0].Description != "Search files" {
		t.Fatalf("%#v", pkgs)
	}
}

func cargoSummaryFixture(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CARGO_HOME", root)
	t.Setenv("CARGO_INSTALL_ROOT", root)
	dir := filepath.Join(root, "registry", "src", "index.crates.io-1949cf8c6b5b557f", "ripgrep-1.0.0")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := `{"installs":{"ripgrep 1.0.0 (registry+https://github.com/rust-lang/crates.io-index)":{"bins":["rg"]}}}`
	if err := os.WriteFile(filepath.Join(root, ".crates2.json"), []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]"), 0600); err != nil {
		t.Fatal(err)
	}

}
