// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

// TerraformRC writes a CLI config that points at a dev build, or returns ""
// for a registry source.
func (s Source) TerraformRC(dir string) (string, error) {
	if s.Kind != Local {
		if s.Version == "" {
			return "", fmt.Errorf("registry source requires a version")
		}
		return "", nil
	}
	rc := map[string]any{
		"provider_installation": map[string]any{
			"dev_overrides": map[string]string{localProviderAddr: s.LocalDir},
			"direct":        map[string]any{},
		},
	}
	data, err := json.MarshalIndent(rc, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "terraform.rc")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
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
