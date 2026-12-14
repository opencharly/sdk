package kit

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/spec"
)

// file_step.go — the effect of one `file:` entry (D-IR-4): content, copy, dir, link,
// download or extract, followed by its owner: and linux_capability:.

// RenderFileScript returns the shell script that applies entry at dest. For content: and
// copy: it holds only what follows placing the bytes, which the caller's transport does.
// ${NAME} in a path or URL is substituted from the candy's `var:` before quoting.
func RenderFileScript(dest string, entry spec.File, candyVars map[string]string) (string, error) {
	sub := func(v string) string { return substituteCandyVars(v, candyVars) }
	to := ShQuoteArg(sub(dest))
	parent := ShQuoteArg(path.Dir(sub(dest)))
	var b strings.Builder
	switch {
	case entry.Content != nil, entry.Copy != "":
	case entry.Dir:
		fmt.Fprintf(&b, "install -d -m%s %s\n", fileMode(entry, "0755"), to)
	case entry.Link != "":
		fmt.Fprintf(&b, "install -d -m0755 %s\nln -sfn %s %s\n", parent, ShQuoteArg(sub(entry.Link)), to)
	case entry.Download != nil, entry.Extract != nil:
		source := entry.Download
		if source == nil {
			source = entry.Extract
		}
		url := sub(string(source.Url))
		sum := strings.TrimPrefix(string(source.Sha256), "sha256:")
		b.WriteString(BuildArchExports())
		b.WriteString(TaskShellPreamble(candyVars))
		b.WriteString("fetch=\"$(mktemp -d)\"\ntrap 'rm -rf \"$fetch\"' EXIT\n")
		fmt.Fprintf(&b, "curl -fL --retry 3 -o \"$fetch/file\" %s\n", ShDoubleQuote(url))
		fmt.Fprintf(&b, "echo \"%s  $fetch/file\" | sha256sum -c - >/dev/null\n", sum)
		if entry.Download != nil {
			fmt.Fprintf(&b, "install -d -m0755 %s\ninstall -m%s \"$fetch/file\" %s\n", parent, fileMode(entry, "0644"), to)
			break
		}
		unpack, err := unpackCommand(url)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "install -d -m%s %s\n"+unpack+"\n", fileMode(entry, "0755"), to, to)
	default:
		return "", fmt.Errorf("file entry %q names no effect", dest)
	}
	if entry.Owner != "" {
		fmt.Fprintf(&b, "chown -h %s %s\n", ShQuoteArg(entry.Owner), to)
	}
	if len(entry.LinuxCapability) > 0 {
		caps := make([]string, 0, len(entry.LinuxCapability))
		for _, c := range entry.LinuxCapability {
			caps = append(caps, "cap_"+strings.TrimPrefix(strings.ToLower(c), "cap_")+"+ep")
		}
		fmt.Fprintf(&b, "setcap %s %s\n", ShQuoteArg(strings.Join(caps, " ")), to)
	}
	return b.String(), nil
}

// unpackCommand is the archive command for url's format, taking the destination directory.
func unpackCommand(url string) (string, error) {
	for _, format := range []struct{ suffix, command string }{
		{".tar.gz", "tar -xzf \"$fetch/file\" -C %s"},
		{".tgz", "tar -xzf \"$fetch/file\" -C %s"},
		{".tar.xz", "tar -xJf \"$fetch/file\" -C %s"},
		{".tar.zst", "tar --zstd -xf \"$fetch/file\" -C %s"},
		{".zip", "unzip -oq \"$fetch/file\" -d %s"},
	} {
		if strings.HasSuffix(url, format.suffix) {
			return format.command, nil
		}
	}
	return "", fmt.Errorf("extract: %q is not a .tar.gz, .tgz, .tar.xz, .tar.zst or .zip archive", url)
}

func fileMode(entry spec.File, def string) string {
	if entry.Mode != "" {
		return entry.Mode
	}
	return def
}

// walkFile places one file: entry on the venue.
func walkFile(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	entry := step.FileEntry
	if entry == nil {
		return nil, fmt.Errorf("file step %q carries no file_entry", step.Dest)
	}
	var content []byte
	switch {
	case entry.Content != nil:
		content = []byte(*entry.Content)
	case entry.Copy != "":
		src := entry.Copy
		if !filepath.IsAbs(src) {
			src = filepath.Join(step.CandyDir, src)
		}
		read, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("read copy source %s: %w", src, err)
		}
		content = read
	}
	if entry.Content != nil || entry.Copy != "" {
		if err := exec.PutFile(ctx, step.Dest, content, ParseTaskMode(entry.Mode, 0o644), isSystem(step.Scope)); err != nil {
			return nil, err
		}
	}
	script, err := RenderFileScript(step.Dest, *entry, step.CandyVars)
	if err != nil {
		return nil, err
	}
	if script != "" {
		if err := runByScope(ctx, exec, step.Scope, "set -e\n"+script); err != nil {
			return nil, err
		}
	}
	return step.ReverseOps, nil
}
