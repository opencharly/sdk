package kit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// file_step.go — the effect of one `file:` entry (D-IR-4): content, copy, dir, link,
// download or extract, followed by its owner: and linux_capability:.

// RenderFileScript returns the shell script that applies entry at dest. For content: and
// copy: it holds only what follows placing the bytes, which the caller's transport does.
// The script runs as the account the file belongs to (D-IR-8), which also owns the directories it
// creates. The caller has substituted every name but the processor's (D-SCH-7).
func RenderFileScript(dest string, entry spec.File) (string, error) {
	to := stepkit.ShQuotePath(dest)
	parent := stepkit.ShMakeParent(dest)
	var b strings.Builder
	if stepkit.NamesArch(filePaths(dest, entry)...) {
		b.WriteString(stepkit.BuildArchExports())
	}
	switch {
	case entry.Content != nil, entry.Copy != "":
	case entry.Dir:
		fmt.Fprintf(&b, "%sinstall -d -m%s %s\n", parent, fileMode(entry, "0755"), to)
	case entry.Link != "":
		fmt.Fprintf(&b, "%sln -sfn %s %s\n", parent, stepkit.ShQuotePath(entry.Link), to)
	case entry.Download != nil, entry.Extract != nil:
		source := entry.Download
		if source == nil {
			source = entry.Extract
		}
		url := string(source.Url)
		sum := strings.TrimPrefix(string(source.Sha256), "sha256:")
		b.WriteString("fetch=\"$(mktemp -d)\"\ntrap 'rm -rf \"$fetch\"' EXIT\n")
		fmt.Fprintf(&b, "curl -fL --retry 3 -o \"$fetch/file\" %s\n", stepkit.ShDoubleQuote(url))
		fmt.Fprintf(&b, "echo \"%s  $fetch/file\" | sha256sum -c - >/dev/null\n", sum)
		if entry.Download != nil {
			fmt.Fprintf(&b, "%sinstall -m%s \"$fetch/file\" %s\n", parent, fileMode(entry, "0644"), to)
			break
		}
		unpack, err := unpackCommand(url)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%sinstall -d -m%s %s\n", parent, fileMode(entry, "0755"), to)
		if entry.Owner == "" {
			fmt.Fprintf(&b, unpack+"\n", to)
		} else {
			// The owner gets what the archive holds, and nothing else that lies in the destination.
			tree := "\"$fetch/tree\""
			fmt.Fprintf(&b, "mkdir %s\n"+unpack+"\nchown -hR %s %s\ncp -a \"$fetch/tree/.\" %s\n", tree, tree, stepkit.ShQuoteArg(entry.Owner), tree, to)
		}
		if entry.Mode != "" { // an archive may carry a mode for its top directory
			fmt.Fprintf(&b, "chmod %s %s\n", entry.Mode, to)
		}
	default:
		return "", fmt.Errorf("file entry %q names no effect", dest)
	}
	if entry.Owner != "" {
		fmt.Fprintf(&b, "chown -h %s %s\n", stepkit.ShQuoteArg(entry.Owner), to)
	}
	if len(entry.LinuxCapability) > 0 {
		caps := make([]string, 0, len(entry.LinuxCapability))
		for _, c := range entry.LinuxCapability {
			caps = append(caps, "cap_"+strings.TrimPrefix(strings.ToLower(c), "cap_")+"+ep")
		}
		fmt.Fprintf(&b, "setcap %s %s\n", stepkit.ShQuoteArg(strings.Join(caps, " ")), to)
	}
	return b.String(), nil
}

// filePaths are the paths and URLs of a file: entry that may name a variable (D-SCH-7).
func filePaths(dest string, entry spec.File) []string {
	paths := []string{dest, entry.Link}
	for _, d := range []*spec.Download{entry.Download, entry.Extract} {
		if d != nil {
			paths = append(paths, string(d.Url))
		}
	}
	return paths
}

// SubstFile returns the entry at dest with sub applied to every path and URL it names.
func SubstFile(dest string, entry spec.File, sub func(string) string) (string, spec.File) {
	entry.Link = sub(entry.Link)
	for _, d := range []**spec.Download{&entry.Download, &entry.Extract} {
		if *d != nil {
			download := **d
			download.Url = spec.Url(sub(string(download.Url)))
			*d = &download
		}
	}
	return sub(dest), entry
}

// unpackCommand is the archive command for url's format, taking the destination directory. What
// it unpacks belongs to the account that runs it, not to the ids the archive carries (D-IR-8).
func unpackCommand(url string) (string, error) {
	for _, format := range []struct{ suffix, command string }{
		{".tar.gz", "tar -xozf \"$fetch/file\" -C %s"},
		{".tgz", "tar -xozf \"$fetch/file\" -C %s"},
		{".tar.xz", "tar -xoJf \"$fetch/file\" -C %s"},
		{".tar.zst", "tar --zstd -xof \"$fetch/file\" -C %s"},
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
		if err := exec.PutFile(ctx, step.Dest, content, stepkit.ParseTaskMode(entry.Mode, 0o644), isSystem(step.Scope)); err != nil {
			return nil, err
		}
	}
	script, err := RenderFileScript(step.Dest, *entry)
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
