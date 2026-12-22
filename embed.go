// Package caliper embeds runtime assets (VERSION, role contracts, skills, and
// the Herdr App caliper-swarm mod) into the single caliper binary.
package caliper

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

//go:embed VERSION roles/*.md skills/caliper/SKILL.md skills/caliper-init/SKILL.md herdr-mod/caliper-swarm/mod.json herdr-mod/caliper-swarm/*.js herdr-mod/caliper-swarm/assets/*.svg
var embeddedFS embed.FS

var validEmbeddedRoles = map[string]bool{
	"researcher": true,
	"architect":  true,
	"engineer":   true,
	"reviewer":   true,
	"verifier":   true,
}

func stripUTF8BOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		return b[3:]
	}
	return b
}

// Version returns the embedded Caliper version string from VERSION.
func Version() string {
	data, err := embeddedFS.ReadFile("VERSION")
	if err != nil {
		return "0.0.0"
	}
	return strings.TrimSpace(string(stripUTF8BOM(data)))
}

// RoleBody returns the embedded markdown contract for one of the standard
// worker roles (researcher, architect, engineer, reviewer, verifier).
func RoleBody(role string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(role))
	if !validEmbeddedRoles[name] {
		return "", fmt.Errorf("unknown role %q (expected researcher, architect, engineer, reviewer, or verifier)", role)
	}
	data, err := embeddedFS.ReadFile("roles/" + name + ".md")
	if err != nil {
		return "", fmt.Errorf("read embedded role %q: %w", name, err)
	}
	return strings.TrimSpace(string(stripUTF8BOM(data))), nil
}

// CaliperSkillMD returns the embedded skills/caliper/SKILL.md bytes.
func CaliperSkillMD() ([]byte, error) {
	data, err := embeddedFS.ReadFile("skills/caliper/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("read embedded caliper SKILL.md: %w", err)
	}
	return stripUTF8BOM(data), nil
}

// CaliperInitSkillMD returns the embedded skills/caliper-init/SKILL.md bytes.
func CaliperInitSkillMD() ([]byte, error) {
	data, err := embeddedFS.ReadFile("skills/caliper-init/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("read embedded caliper-init SKILL.md: %w", err)
	}
	return stripUTF8BOM(data), nil
}

// HerdrModFS returns an fs.FS rooted at herdr-mod/caliper-swarm.
func HerdrModFS() (fs.FS, error) {
	sub, err := fs.Sub(embeddedFS, "herdr-mod/caliper-swarm")
	if err != nil {
		return nil, fmt.Errorf("open embedded herdr-mod/caliper-swarm: %w", err)
	}
	return sub, nil
}
