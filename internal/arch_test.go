package internal

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "my-go-app/internal/"

var deletedLegacyPackages = []string{
	"handlers",
	"services",
	"repositories",
	"dto",
	"routes",
	"figma",
	"agenttokens",
}

func isPackageOrSubpkg(imp, target string) bool {
	return imp == target || strings.HasPrefix(imp, target+"/")
}

func TestModularMonolithArchitectureBoundaries(t *testing.T) {
	for _, legacy := range deletedLegacyPackages {
		if _, err := os.Stat(legacy); !os.IsNotExist(err) {
			t.Errorf("legacy directory internal/%s must remain deleted (stat err=%v)", legacy, err)
		}
	}

	fset := token.NewFileSet()
	repoRoot := filepath.Clean("..")

	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			switch d.Name() {
			case "testdata", "vendor", "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("failed to parse %s: %v", path, err)
			return nil
		}

		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		pkgRel := filepath.ToSlash(filepath.Dir(rel))

		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Errorf("invalid import literal in %s: %v", rel, err)
				continue
			}

			// 1. internal/platform/... never imports internal/modules/... or internal/app
			if pkgRel == "internal/platform" || strings.HasPrefix(pkgRel, "internal/platform/") {
				if isPackageOrSubpkg(imp, modulePrefix+"modules") || isPackageOrSubpkg(imp, modulePrefix+"app") {
					t.Errorf("%s: platform package must not import %q", rel, imp)
				}
			}

			// 2. internal/modules/appdata never imports internal/modules/commerce or internal/modules/payments
			if pkgRel == "internal/modules/appdata" || strings.HasPrefix(pkgRel, "internal/modules/appdata/") {
				if isPackageOrSubpkg(imp, modulePrefix+"modules/commerce") ||
					isPackageOrSubpkg(imp, modulePrefix+"modules/payments") {
					t.Errorf("%s: appdata module must not import %q", rel, imp)
				}
			}

			// 3. internal/modules/payments never imports internal/modules/commerce or internal/modules/appdata
			if pkgRel == "internal/modules/payments" || strings.HasPrefix(pkgRel, "internal/modules/payments/") {
				if isPackageOrSubpkg(imp, modulePrefix+"modules/commerce") ||
					isPackageOrSubpkg(imp, modulePrefix+"modules/appdata") {
					t.Errorf("%s: payments module must not import %q", rel, imp)
				}
			}

			// 4. internal/modules/... never imports internal/app (composition root)
			if pkgRel == "internal/modules" || strings.HasPrefix(pkgRel, "internal/modules/") {
				if isPackageOrSubpkg(imp, modulePrefix+"app") {
					t.Errorf("%s: module must not import composition root %q", rel, imp)
				}
			}

			// 5. Zero references to deleted legacy packages anywhere in the repository
			for _, legacy := range deletedLegacyPackages {
				if isPackageOrSubpkg(imp, modulePrefix+legacy) {
					t.Errorf("%s: must not import deleted legacy package %q", rel, imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir failed: %v", err)
	}
}
