// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Kind selects where Terraform loads the rhcs provider from.
type Kind int

const (
	// Local is the provider built from the working tree (`make install`).
	Local Kind = iota
	// Registry is a published terraform-redhat/rhcs version.
	Registry
)

const (
	localProviderAddr    = "terraform.local/local/rhcs"
	registryProviderAddr = "terraform-redhat/rhcs"
)

// Source is the provider under test.
type Source struct {
	Kind     Kind
	Version  string
	LocalDir string
}

// RequiredProviders renders the required_providers block for the source.
func (s Source) RequiredProviders() string {
	if s.Kind == Local {
		return fmt.Sprintf(`required_providers {
    rhcs = {
      source  = %q
      version = ">= 0.0.1"
    }
  }`, localProviderAddr)
	}
	return fmt.Sprintf(`required_providers {
    rhcs = {
      source  = %q
      version = "= %s"
    }
  }`, registryProviderAddr, s.Version)
}

// TerraformRC writes a CLI config that points at the dev build `make install`
// placed under the local plugin directory, or returns "" for a registry source.
func (s Source) TerraformRC(rcDir string) (string, error) {
	if s.Kind != Local {
		if s.Version == "" {
			return "", fmt.Errorf("registry source requires a version")
		}
		return "", nil
	}
	pluginDir := s.LocalDir
	if pluginDir == "" {
		var err error
		pluginDir, err = localPluginDir()
		if err != nil {
			return "", err
		}
	}
	// TF_CLI_CONFIG_FILE is HCL, not JSON. A filesystem_mirror does not resolve
	// a synthetic host such as terraform.local, so dev_overrides is the working
	// mechanism for the local build.
	content := fmt.Sprintf(`provider_installation {
  dev_overrides {
    %q = %q
  }
  direct {}
}
`, localProviderAddr, pluginDir)
	path := filepath.Join(rcDir, "terraform.rc")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// localPluginDir finds the directory holding the provider binary written by
// `make install`: <plugins>/terraform.local/local/rhcs/<version>/<os>_<arch>.
func localPluginDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(home, ".terraform.d", "plugins", "terraform.local", "local", "rhcs")
	matches, err := filepath.Glob(filepath.Join(root, "*", "*", "terraform-provider-rhcs"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("no provider build under %s; run make install", root)
	}
	sort.Strings(matches)
	return filepath.Dir(matches[len(matches)-1]), nil
}

// Label identifies the provider in report rows and version gating. A dev build
// is "dev" because `make install` stamps every local build with the same
// version, which would otherwise be mistaken for an old release.
func (s Source) Label() string {
	if s.Kind == Local {
		return "dev"
	}
	return s.Version
}
