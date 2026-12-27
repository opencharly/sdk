package ospackage

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/opencharly/spec/spec"
)

// Repository is a `package_repo` action as `file` and `command` actions for a system with this package manager, in the
// order they are applied (D-IR-1). key is what the repository's `gpgkey` address holds, and is empty for a repository
// without one: that repository is held to the keys the system has.
func Repository(manager spec.PackageManager, repo spec.ActionPackageRepo, key []byte) ([]spec.Action, error) {
	actions, err := repository(manager, repo, key)
	if err != nil {
		return nil, fmt.Errorf("package_repo %s: %w", repo.Name, err)
	}
	return actions, nil
}

func repository(manager spec.PackageManager, repo spec.ActionPackageRepo, key []byte) ([]spec.Action, error) {
	write, ok := repositories[manager]
	if !ok {
		return nil, fmt.Errorf("no repository is known for the package manager %q, only for %s", manager, slices.Sorted(maps.Keys(repositories)))
	}
	if strings.ContainsFunc(string(repo.Url), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return nil, fmt.Errorf("the address %q has a space or a control character", repo.Url)
	}
	if (repo.Gpgkey == "") != (len(key) == 0) {
		return nil, errors.New("a repository has the address of its key and the key itself, or neither")
	}
	var keys publicKeys
	if len(key) > 0 {
		var err error
		if keys, err = readPublicKeys(key); err != nil {
			return nil, fmt.Errorf("the key of %s: %w", repo.Gpgkey, err)
		}
	}
	return write(repo, keys)
}

// repositories has what each package manager needs. A file is named `charly-<name>`, so it is never one of the system's.
var repositories = map[spec.PackageManager]func(spec.ActionPackageRepo, publicKeys) ([]spec.Action, error){
	"apt": aptRepository,
	"dnf": func(repo spec.ActionPackageRepo, keys publicKeys) ([]spec.Action, error) {
		return rpmRepository("/etc/yum.repos.d", repo, keys)
	},
	"zypper": func(repo spec.ActionPackageRepo, keys publicKeys) ([]spec.Action, error) {
		actions, err := rpmRepository("/etc/zypp/repos.d", repo, keys)
		if err != nil {
			return nil, err
		}
		// zypper takes no key of a repository by itself.
		for _, print := range keys.fingerprint {
			actions = append(actions, command("rpm --import "+rpmKey(repo),
				// The version of the package of a key is its fingerprint, or the last eight digits of it.
				`rpm -q gpg-pubkey --qf '%{version}\n' | grep -qiE '^([0-9a-f]+)?`+print[len(print)-8:]+`$'`))
		}
		return actions, nil
	},
	"pacman": pacmanRepository,
}

// aptRepository is one file, which has the key inside. The key counts for this repository alone, and apt reads it there
// armored, while a key in a file of its own has to have the ending of its format. The address names the directory of a
// component, `<base>/dists/<suite>/<component>`.
func aptRepository(repo spec.ActionPackageRepo, keys publicKeys) ([]spec.Action, error) {
	const dists = "/dists/"
	address := strings.TrimSuffix(string(repo.Url), "/")
	at := strings.LastIndex(address, dists)
	if at < 0 {
		return nil, fmt.Errorf("%s names no suite and component: an apt repository is written <base>/dists/<suite>/<component>", repo.Url)
	}
	directory := address[at+len(dists):]
	cut := strings.LastIndex(directory, "/")
	if cut < 1 || cut == len(directory)-1 {
		return nil, fmt.Errorf("%s names no suite or no component: an apt repository is written <base>/dists/<suite>/<component>", repo.Url)
	}
	text := fmt.Sprintf("Types: deb\nURIs: %s\nSuites: %s\nComponents: %s\n", address[:at], directory[:cut], directory[cut+1:])
	if keys.armored != "" {
		text += "Signed-By:\n"
		for line := range strings.Lines(keys.armored) {
			if line == "\n" {
				line = ".\n"
			}
			text += " " + line
		}
	}
	return []spec.Action{file("/etc/apt/sources.list.d/charly-"+string(repo.Name)+".sources", text)}, nil
}

// rpmRepository is the file of a repository and the file of its key, for dnf and for zypper.
func rpmRepository(dir string, repo spec.ActionPackageRepo, keys publicKeys) ([]spec.Action, error) {
	if strings.HasSuffix(string(repo.Url), ".repo") {
		return nil, fmt.Errorf("%s is a file that describes a repository: write the baseurl it has, and its gpgkey", repo.Url)
	}
	text := fmt.Sprintf("[%s]\nname=%[1]s\nbaseurl=%s\nenabled=1\ngpgcheck=1\n", repo.Name, repo.Url)
	var actions []spec.Action
	if keys.armored != "" {
		text += "gpgkey=file://" + rpmKey(repo) + "\n"
		actions = append(actions, file(rpmKey(repo), keys.armored))
	}
	return append(actions, file(dir+"/charly-"+string(repo.Name)+".repo", text)), nil
}

func rpmKey(repo spec.ActionPackageRepo) string {
	return "/etc/pki/rpm-gpg/charly-" + string(repo.Name) + ".asc"
}

// pacmanRepository is the section of a repository in a file of its own, which `pacman.conf` includes by its name. pacman
// has one keyring for all repositories, and trusts a key in it that is signed locally.
func pacmanRepository(repo spec.ActionPackageRepo, keys publicKeys) ([]spec.Action, error) {
	const dir = "/etc/pacman.d/charly-"
	section := dir + string(repo.Name) + ".conf"
	actions := []spec.Action{file(section, fmt.Sprintf("[%s]\nServer = %s\nSigLevel = Required DatabaseOptional\n", repo.Name, repo.Url))}
	if keys.armored != "" {
		at := dir + string(repo.Name) + ".asc"
		actions = append(actions, file(at, keys.armored))
		for _, print := range keys.fingerprint {
			actions = append(actions, command("pacman-key --init && pacman-key --add "+at+" && pacman-key --lsign-key "+print,
				"gpg --homedir /etc/pacman.d/gnupg --no-permission-warning --batch --with-colons --list-keys "+print+" | grep -q '^pub:[fu]:'"))
		}
	}
	// The line comes last: pacman does nothing while it includes a file that is not there.
	include := "Include = " + section
	return append(actions, command(`printf '\n%s\n' '`+include+`' >> /etc/pacman.conf`, "grep -qxF '"+include+"' /etc/pacman.conf")), nil
}

func file(path, content string) spec.Action {
	return spec.Action{"file": map[string]any{"path": path, "content": content, "mode": "0644"}}
}

func command(line, unless string) spec.Action {
	return spec.Action{"command": map[string]any{"command": line, "guard": map[string]any{"unless": unless}}}
}
