// Package skill holds the agent skill that ships with smscli.
package skill

import _ "embed"

// Content is SKILL.md, installed by `smscli skill install`.
//
//go:embed SKILL.md
var Content []byte

// Revision numbers the skill's content. An installed skill is refreshed
// only by a smscli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md (a test checks).
const Revision = 1

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "5b59c1d12e405df3b0124122f42effbb46998c949e642907d1a27f08b61fc86f"
