package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Signing-key selection and Log signature status. The keys a
// commit can be signed with depend on gpg.format: openpgp keys
// come from the gpg program's secret-key list, ssh keys are the
// public-key files in ~/.ssh (git signs with the matching
// private key, or an agent). Headlane only lists keys; creating,
// importing or trusting keys stays with gpg/ssh-keygen, and a
// missing tool is a note, not an error — the picker then offers
// only "git config default", which is the truth.

// SigningKey is one selectable signing key.
type SigningKey struct {
	// ID is what -S<key> / tag -u <key> receives: a GPG
	// fingerprint (or key id), or an SSH public-key path.
	ID string
	// UID is the human label: the GPG user id, or the SSH key
	// file name plus its comment when it has one.
	UID string
	// Format is "openpgp" or "ssh".
	Format string
	// Configured marks the key user.signingkey already names,
	// so the picker can say which one git config would use.
	Configured bool
}

// Label is the picker's one-line text for the key.
func (k SigningKey) Label() string {
	short := k.ID
	if k.Format == "ssh" {
		short = filepath.Base(k.ID)
	} else if len(short) > 16 {
		short = "…" + short[len(short)-16:]
	}
	label := k.UID
	if label == "" {
		label = short
	} else if k.Format != "ssh" {
		label += " (" + short + ")"
	}
	if k.Configured {
		label += " — git config"
	}
	return label
}

// validSigningKey rejects keys that cannot ride in -S<key>:
// empty is fine (git config decides), control characters and a
// leading '-' are not. Spaces stay legal — an SSH key path may
// contain them, and the value is one argument, never a shell.
func validSigningKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	if strings.HasPrefix(key, "-") {
		return fmt.Errorf("signing key cannot start with '-': %q", key)
	}
	if strings.ContainsFunc(key, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return fmt.Errorf("signing key contains control characters: %q", key)
	}
	return nil
}

// SigningKeys lists the keys the configured gpg.format can sign
// with, plus a note explaining an empty or partial list (tool
// missing, no secret keys, x509 has no listing). The configured
// user.signingkey is always present in the list when set — even
// when the tool cannot list it — marked Configured, so choosing
// "git config default" and choosing that key stay distinguishable
// and a saved override never silently vanishes. An error means
// git config itself could not be read.
func (r *Repo) SigningKeys(ctx context.Context) ([]SigningKey, string, error) {
	_, format, configKey, err := r.SigningConfig(ctx)
	if err != nil {
		return nil, "", err
	}
	var keys []SigningKey
	var note string
	switch format {
	case "ssh":
		keys, note = r.sshSigningKeys(configKey)
	case "x509":
		note = "gpg.format is x509 — Headlane cannot list X.509 signing " +
			"certificates; git config's user.signingkey decides."
	default: // openpgp and anything git treats as such
		keys, note = r.gpgSigningKeys(ctx, configKey)
	}
	if configKey != "" {
		found := false
		for i := range keys {
			if sameSigningKey(keys[i].ID, configKey) {
				keys[i].Configured = true
				found = true
			}
		}
		if !found {
			keys = append([]SigningKey{{
				ID: configKey, UID: "git config user.signingkey",
				Format: format, Configured: true,
			}}, keys...)
		}
	}
	return keys, note, nil
}

// sameSigningKey compares a listed key with the configured one:
// exact, or a GPG key id that is the fingerprint's tail, or the
// same SSH path written with ~.
func sameSigningKey(listed, configured string) bool {
	if listed == configured {
		return true
	}
	if len(configured) >= 8 && strings.HasSuffix(
		strings.ToUpper(listed), strings.ToUpper(configured)) &&
		isHex(strings.ToLower(configured)) {
		return true
	}
	return expandHome(listed) == expandHome(configured)
}

func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// gpgProgram is the program git would sign with: gpg.openpgp.program,
// then gpg.program, then "gpg".
func (r *Repo) gpgProgram(ctx context.Context) string {
	out, err := r.runner.Run(ctx, r.Root, "config", "--list", "-z")
	if err != nil {
		return "gpg"
	}
	program := ""
	for _, entry := range strings.Split(string(out), "\x00") {
		k, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			continue
		}
		switch k {
		case "gpg.program":
			if program == "" {
				program = value
			}
		case "gpg.openpgp.program":
			program = value
		}
	}
	if program == "" {
		return "gpg"
	}
	return program
}

func (r *Repo) gpgSigningKeys(ctx context.Context, _ string) ([]SigningKey, string) {
	program := r.gpgProgram(ctx)
	run := r.gpgRunner
	if run == nil {
		run = func(ctx context.Context, program string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, program, args...)
			cmd.Dir = r.Root
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = err.Error()
				}
				return nil, fmt.Errorf("%s %s: %s", program,
					strings.Join(args, " "), msg)
			}
			return stdout.Bytes(), nil
		}
	}
	out, err := run(ctx, program,
		"--list-secret-keys", "--with-colons", "--with-fingerprint")
	if err != nil {
		return nil, "Cannot list GPG keys (" + err.Error() + ") — " +
			"install GnuPG or set user.signingkey in git config; " +
			"\"git config default\" still works."
	}
	keys := parseGPGSecretKeys(string(out))
	if len(keys) == 0 {
		return nil, "No GPG secret keys found — create or import one " +
			"with gpg, or set user.signingkey in git config."
	}
	return keys, ""
}

// parseGPGSecretKeys reads `gpg --list-secret-keys --with-colons`
// output: each sec record starts a key, the following fpr gives
// the fingerprint and the first uid the label. Revoked and
// disabled keys are dropped (gpg would refuse to sign with
// them); expired keys stay, labelled, because git's refusal is
// clearer than a silently missing key.
func parseGPGSecretKeys(out string) []SigningKey {
	var keys []SigningKey
	var current *SigningKey
	uidSeen := false
	flush := func() {
		if current != nil && current.ID != "" {
			keys = append(keys, *current)
		}
		current = nil
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 10 {
			continue
		}
		switch fields[0] {
		case "sec":
			flush()
			validity := fields[1]
			if validity == "r" || validity == "d" {
				continue // revoked/disabled: not signable
			}
			current = &SigningKey{ID: fields[4], Format: "openpgp"}
			uidSeen = false
			if validity == "e" {
				current.UID = "(expired) "
			}
		case "fpr":
			if current != nil && fields[9] != "" {
				current.ID = fields[9]
			}
		case "uid":
			if current != nil && !uidSeen {
				current.UID += unescapeGPGUID(fields[9])
				uidSeen = true
			}
		}
	}
	flush()
	return keys
}

// unescapeGPGUID undoes gpg's \xNN escaping in --with-colons uids.
func unescapeGPGUID(uid string) string {
	var b strings.Builder
	for i := 0; i < len(uid); i++ {
		if uid[i] == '\\' && i+3 < len(uid) && uid[i+1] == 'x' {
			if n, err := strconv.ParseUint(uid[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(uid[i])
	}
	return b.String()
}

// sshSigningKeys lists ~/.ssh/*.pub. The ID is the public-key
// path (what user.signingkey holds and -S<path> accepts); the
// label carries the key comment when the file has one.
func (r *Repo) sshSigningKeys(_ string) ([]SigningKey, string) {
	dir := r.sshDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "Cannot find your home directory to list ~/.ssh keys."
		}
		dir = filepath.Join(home, ".ssh")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "No SSH keys listed: " + dir + " is unreadable (" +
			err.Error() + "). Set user.signingkey in git config instead."
	}
	var keys []SigningKey
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		uid := entry.Name()
		if data, err := os.ReadFile(path); err == nil {
			// "ssh-ed25519 AAAA… comment"
			if fields := strings.Fields(string(data)); len(fields) >= 3 {
				uid = entry.Name() + " " + strings.Join(fields[2:], " ")
			} else if len(fields) >= 1 {
				uid = entry.Name() + " (" + fields[0] + ")"
			}
		}
		keys = append(keys, SigningKey{ID: path, UID: uid, Format: "ssh"})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].ID < keys[j].ID })
	if len(keys) == 0 {
		return nil, "No SSH public keys in " + dir + " — create one with " +
			"ssh-keygen, or set user.signingkey in git config."
	}
	return keys, ""
}

// SignatureBadge is the Log's one-glyph signature mark, "" when
// the commit is unsigned (N) or the code is unknown — an
// unsigned commit gets no badge, never a misleading one.
func (c Commit) SignatureBadge() string {
	switch c.Signature {
	case "G":
		return "✓"
	case "B", "R":
		return "✗"
	case "U", "E":
		return "?"
	case "X", "Y":
		return "✓!"
	}
	return ""
}

// SignatureDescription is the honest sentence behind the badge,
// naming the signer when git reported one. "" for unsigned.
func (c Commit) SignatureDescription() string {
	var what string
	switch c.Signature {
	case "G":
		what = "✓ signed"
	case "B":
		what = "✗ bad signature"
	case "U":
		what = "? signed, untrusted key"
	case "X":
		what = "✓! signature expired"
	case "Y":
		what = "✓! signed with an expired key"
	case "R":
		what = "✗ signed with a revoked key"
	case "E":
		what = "? signature cannot be checked (key missing?)"
	default:
		return ""
	}
	if c.Signer != "" {
		what += " by " + c.Signer
	}
	return what
}
