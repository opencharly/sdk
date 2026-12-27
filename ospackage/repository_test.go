package ospackage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
)

// shopKey is a public key of a repository, and shopPrint its fingerprint as gpg prints it.
const (
	shopKey = `mDMEazEY4xYJKwYBBAHaRw8BAQdABQ38wl7iqFcaLALPaLlcOixHJVKWtlFBEQFS
nXijOmW0F1Nob3AgPGtleXNAZXhhbXBsZS5vcmc+iJAEExYKADgWIQTr/CGneePX
d3j59Q4qp8HROEPWegUCazEY4wIbAwULCQgHAgYVCgkICwIEFgIDAQIeAQIXgAAK
CRAqp8HROEPWersyAP9kAo9pBXP46AoQc0hDcHtbxJ9R1qNj/NABXJgmMv8LCwEA
olCFXAwDsNWKqXMlyjAZGgPaGcZVaXB4mRvQ679ZVAk=`
	shopPrint = "EBFC21A779E3D77778F9F50E2AA7C1D13843D67A"
	armored   = armorBegin + "\n\n" + shopKey + "\n" + armorEnd + "\n"
)

func binaryKey(t *testing.T) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(shopKey, "\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func text(path, content string) spec.Action {
	return spec.Action{"file": map[string]any{"path": path, "content": content, "mode": "0644"}}
}

func run(line, unless string) spec.Action {
	return spec.Action{"command": map[string]any{"command": line, "guard": map[string]any{"unless": unless}}}
}

// TestEachManagerGetsItsActions (D-IR-3): the actions of one repository for each package manager, with a key and
// without one. Each is an action of the contract, and an armored key gives what the binary one gives.
func TestEachManagerGetsItsActions(t *testing.T) {
	const (
		address = "https://example.org/shop"
		rpmText = "[shop]\nname=shop\nbaseurl=https://example.org/shop/$releasever\nenabled=1\ngpgcheck=1\n"
		aptText = "Types: deb\nURIs: https://example.org/shop\nSuites: trixie\nComponents: main\n"
		rpmAt   = "/etc/pki/rpm-gpg/charly-shop.asc"
		include = "Include = /etc/pacman.d/charly-shop.conf"
	)
	section := text("/etc/pacman.d/charly-shop.conf", "[shop]\nServer = https://example.org/shop\nSigLevel = Required DatabaseOptional\n")
	included := run(`printf '\n%s\n' '`+include+`' >> /etc/pacman.conf`, "grep -qxF '"+include+"' /etc/pacman.conf")
	for manager, c := range map[spec.PackageManager]struct {
		url         spec.Url
		plain, with []spec.Action
	}{
		"apt": {address + "/dists/trixie/main",
			[]spec.Action{text("/etc/apt/sources.list.d/charly-shop.sources", aptText)},
			[]spec.Action{text("/etc/apt/sources.list.d/charly-shop.sources", aptText+`Signed-By:
 -----BEGIN PGP PUBLIC KEY BLOCK-----
 .
 mDMEazEY4xYJKwYBBAHaRw8BAQdABQ38wl7iqFcaLALPaLlcOixHJVKWtlFBEQFS
 nXijOmW0F1Nob3AgPGtleXNAZXhhbXBsZS5vcmc+iJAEExYKADgWIQTr/CGneePX
 d3j59Q4qp8HROEPWegUCazEY4wIbAwULCQgHAgYVCgkICwIEFgIDAQIeAQIXgAAK
 CRAqp8HROEPWersyAP9kAo9pBXP46AoQc0hDcHtbxJ9R1qNj/NABXJgmMv8LCwEA
 olCFXAwDsNWKqXMlyjAZGgPaGcZVaXB4mRvQ679ZVAk=
 -----END PGP PUBLIC KEY BLOCK-----
`)}},
		"dnf": {address + "/$releasever",
			[]spec.Action{text("/etc/yum.repos.d/charly-shop.repo", rpmText)},
			[]spec.Action{text(rpmAt, armored), text("/etc/yum.repos.d/charly-shop.repo", rpmText+"gpgkey=file://"+rpmAt+"\n")}},
		"zypper": {address + "/$releasever",
			[]spec.Action{text("/etc/zypp/repos.d/charly-shop.repo", rpmText)},
			[]spec.Action{text(rpmAt, armored), text("/etc/zypp/repos.d/charly-shop.repo", rpmText+"gpgkey=file://"+rpmAt+"\n"),
				run("rpm --import "+rpmAt, `rpm -q gpg-pubkey --qf '%{version}\n' | grep -qiE '^([0-9a-f]+)?`+shopPrint[32:]+`$'`)}},
		"pacman": {address,
			[]spec.Action{section, included},
			[]spec.Action{section, text("/etc/pacman.d/charly-shop.asc", armored),
				run("pacman-key --init && pacman-key --add /etc/pacman.d/charly-shop.asc && pacman-key --lsign-key "+shopPrint,
					"gpg --homedir /etc/pacman.d/gnupg --no-permission-warning --batch --with-colons --list-keys "+shopPrint+" | grep -q '^pub:[fu]:'"),
				included}},
	} {
		repo := spec.ActionPackageRepo{Name: "shop", Url: c.url}
		check := func(key []byte, want []spec.Action) {
			t.Helper()
			got, err := Repository(manager, repo, key)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s:\n%v, %v; want\n%v", manager, got, err, want)
			}
			for _, action := range got {
				if err := climodel.ValidateGenerated("#Action", action); err != nil {
					t.Errorf("%s: %v is no action: %v", manager, action, err)
				}
			}
		}
		check(nil, c.plain)
		repo.Gpgkey = "https://example.org/key"
		check(binaryKey(t), c.with)
		check([]byte("a line before it\n"+armorBegin+"\r\nComment: shop\r\n\r\n"+strings.ReplaceAll(shopKey, "\n", "\r\n")+"\r\n=abcd\r\n"+armorEnd), c.with)
	}
}

// TestAnAptAddressIsSplitAtItsLastDists: the base, the suite and the component of an address.
func TestAnAptAddressIsSplitAtItsLastDists(t *testing.T) {
	for url, want := range map[spec.Url]string{
		"https://deb.nodesource.com/node_22.x/dists/nodistro/main":    "https://deb.nodesource.com/node_22.x|nodistro|main",
		"https://download.docker.com/linux/ubuntu/dists/noble/stable": "https://download.docker.com/linux/ubuntu|noble|stable",
		"https://pkgs.tailscale.com/stable/debian/dists/trixie/main/": "https://pkgs.tailscale.com/stable/debian|trixie|main",
		"https://example.org/dists/a/dists/stable/updates/main":       "https://example.org/dists/a|stable/updates|main",
		"https://example.org/dists/s/main":                            "https://example.org|s|main",
	} {
		got, err := Repository("apt", spec.ActionPackageRepo{Name: "shop", Url: url}, nil)
		if err != nil {
			t.Errorf("%s: %v", url, err)
			continue
		}
		part := strings.Split(want, "|")
		content := "Types: deb\nURIs: " + part[0] + "\nSuites: " + part[1] + "\nComponents: " + part[2] + "\n"
		if raw, _ := json.Marshal(got); !reflect.DeepEqual(got, []spec.Action{text("/etc/apt/sources.list.d/charly-shop.sources", content)}) {
			t.Errorf("%s gives %s, want %q", url, raw, content)
		}
	}
}

// TestARepositoryIsRefused: what cannot be written is an error that names the entry, and nothing stands in for it.
func TestARepositoryIsRefused(t *testing.T) {
	key := binaryKey(t)
	const good = "https://example.org/shop/dists/stable/main"
	for name, c := range map[string]struct {
		manager     spec.PackageManager
		url, gpgkey spec.Url
		key         []byte
		want        string
	}{
		"a manager without a row":            {"apk", good, "", nil, `no repository is known for the package manager "apk", only for [apt dnf pacman zypper]`},
		"a line in the address":              {"dnf", "https://example.org/shop\ngpgcheck=0", "", nil, "has a space or a control character"},
		"a space in the address":             {"dnf", "https://example.org/a shop", "", nil, "has a space or a control character"},
		"a control character in the address": {"dnf", "https://example.org/\x01", "", nil, "has a space or a control character"},
		"no dists":                           {"apt", "https://example.org/shop", "", nil, "names no suite and component"},
		"no component":                       {"apt", "https://example.org/shop/dists/stable", "", nil, "names no suite or no component"},
		"no suite":                           {"apt", "https://example.org/shop/dists//main", "", nil, "names no suite or no component"},
		"an empty component":                 {"apt", "https://example.org/shop/dists/stable//", "", nil, "names no suite or no component"},
		"a file of dnf":                      {"dnf", "https://example.org/shop.repo", "", nil, "is a file that describes a repository"},
		"a file of zypper":                   {"zypper", "https://example.org/shop.repo", "", nil, "is a file that describes a repository"},
		"an address without its key":         {"apt", good, "https://example.org/key", nil, "or neither"},
		"a key without its address":          {"apt", good, "", key, "or neither"},
		"a page instead of a key":            {"apt", good, "https://example.org/key", []byte("<html>404</html>"), "the key of https://example.org/key: it is no OpenPGP public key"},
		"a key that is cut off":              {"apt", good, "https://example.org/key", key[:len(key)-1], "it is cut off"},
		"a packet of another kind":           {"apt", good, "https://example.org/key", []byte{0xcd, 1, 'x'}, "does not begin with an OpenPGP public key"},
		"a key of version 3":                 {"apt", good, "https://example.org/key", []byte{0xc6, 1, 3}, "has the version 3"},
		"a key without a body":               {"apt", good, "https://example.org/key", []byte{0xc6, 0}, "is empty"},
		"a block without an end":             {"apt", good, "https://example.org/key", []byte(armorBegin + "\n\n" + shopKey), "has no end"},
		"a block without an empty line":      {"apt", good, "https://example.org/key", []byte(armorBegin + "\n" + shopKey + armorEnd), "no empty line"},
		"a block that is no base64":          {"apt", good, "https://example.org/key", []byte(armorBegin + "\n\n!\n" + armorEnd), "an armored block: illegal base64"},
		"an empty block":                     {"apt", good, "https://example.org/key", []byte(armorBegin + "\n\n\n" + armorEnd), "has no OpenPGP public key"},
	} {
		got, err := Repository(c.manager, spec.ActionPackageRepo{Name: "shop", Url: c.url, Gpgkey: c.gpgkey}, c.key)
		if got != nil || err == nil || !strings.HasPrefix(err.Error(), "package_repo shop: ") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v; want %q", name, got, err, c.want)
		}
	}
}

// TestThePacketsOfAKeyAreRead: each form a length has, more than one key in a file, and a key of version 6.
func TestThePacketsOfAKeyAreRead(t *testing.T) {
	key := binaryKey(t)
	_, body, rest, err := packet(key)
	if err != nil {
		t.Fatal(err)
	}
	n := byte(len(body))
	for name, head := range map[string][]byte{
		"legacy, one byte":    {0x98, n},
		"legacy, two bytes":   {0x99, 0, n},
		"legacy, four bytes":  {0x9a, 0, 0, 0, n},
		"current, one byte":   {0xc6, n},
		"current, five bytes": {0xc6, 0xff, 0, 0, 0, n},
	} {
		if got, err := fingerprints(slices.Concat(head, body, rest)); err != nil || !slices.Equal(got, []string{shopPrint}) {
			t.Errorf("%s: %v, %v; want %s", name, got, err, shopPrint)
		}
	}
	two := slices.Concat([]byte{0xcd, 192, 8}, bytes.Repeat([]byte{'u'}, 200)) // a user ID with a length of two bytes
	if got, err := fingerprints(slices.Concat(key, two, key)); err != nil || !slices.Equal(got, []string{shopPrint, shopPrint}) {
		t.Errorf("two keys: %v, %v", got, err)
	}
	keys, err := readPublicKeys([]byte(armored + armored))
	if err != nil || len(keys.fingerprint) != 2 {
		t.Errorf("two blocks: %v, %v", keys.fingerprint, err)
	}
	// The example of RFC 9580, A.3.
	six, _ := base64.StdEncoding.DecodeString("xioGY4d/4xsAAAAg+U2nu0jWCmHlZ3BqZYfQMxmZu52JGggkLq2EVD34laM=")
	if got, err := fingerprints(six); err != nil || !slices.Equal(got, []string{"CB186C4F0609A697E4D52DFA6C722B0C1F1E27C18A56708F6525EC27BAD9ACC9"}) {
		t.Errorf("version 6: %v, %v", got, err)
	}
	const short, open = "it is cut off", "has no fixed length"
	for _, c := range []struct {
		data []byte
		want string
	}{
		{slices.Concat([]byte{0x18, n}, body), short}, // the first bit of a packet is set
		{[]byte{0xc6}, short},
		{[]byte{0xc6, 192}, short},
		{[]byte{0xc6, 0xff, 0}, short},
		{[]byte{0x99, 0}, short},
		{[]byte{0xc6, 0xe0, 4}, open},
		{[]byte{0x9b, 4}, open},
	} {
		if got, err := fingerprints(c.data); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%x: %v, %v; want %q", c.data, got, err, c.want)
		}
	}

}
