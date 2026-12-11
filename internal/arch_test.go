package internal

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "my-go-app/internal/"

func isPackageOrSubpkg(imp, target string) bool {
	return imp == target || strings.HasPrefix(imp, target+"/")
}

func TestModularMonolithArchitectureBoundaries(t *testing.T) {
	fset := token.NewFileSet()

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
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

		pkgRel := filepath.ToSlash(filepath.Dir(path))
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Errorf("invalid import literal in %s: %v", path, err)
				continue
			}

			// 1. internal/platform/... never imports internal/modules/...
			if (pkgRel == "platform" || strings.HasPrefix(pkgRel, "platform/")) &&
				isPackageOrSubpkg(imp, modulePrefix+"modules") {
				t.Errorf("%s: platform package must not import module %q", path, imp)
			}

			// 2. internal/modules/appdata never imports internal/modules/commerce or internal/modules/payments
			if pkgRel == "modules/appdata" || strings.HasPrefix(pkgRel, "modules/appdata/") {
				if isPackageOrSubpkg(imp, modulePrefix+"modules/commerce") ||
					isPackageOrSubpkg(imp, modulePrefix+"modules/payments") {
					t.Errorf("%s: appdata module must not import %q", path, imp)
				}
			}

			// 3. internal/modules/payments never imports internal/modules/commerce or internal/modules/appdata
			if pkgRel == "modules/payments" || strings.HasPrefix(pkgRel, "modules/payments/") {
				if isPackageOrSubpkg(imp, modulePrefix+"modules/commerce") ||
					isPackageOrSubpkg(imp, modulePrefix+"modules/appdata") {
					t.Errorf("%s: payments module must not import %q", path, imp)
				}
			}

			// 4. internal/modules/... never imports internal/handlers, internal/services, or internal/routes
			if pkgRel == "modules" || strings.HasPrefix(pkgRel, "modules/") {
				if isPackageOrSubpkg(imp, modulePrefix+"handlers") ||
					isPackageOrSubpkg(imp, modulePrefix+"services") ||
					isPackageOrSubpkg(imp, modulePrefix+"routes") {
					t.Errorf("%s: module must not import legacy layer %q", path, imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir failed: %v", err)
	}
}
