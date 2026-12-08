package compute

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	aliceKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAliceKeyOne alice@example"
	aliceKey2 = "ssh-rsa AAAAB3NzaC1yc2EAliceKeyTwo alice@laptop"
	bobKey    = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBobKey bob@example"
)

func metadata(pairs ...string) []MetadataItem {
	var items []MetadataItem
	for i := 0; i < len(pairs); i += 2 {
		items = append(items, MetadataItem{Key: pairs[i], Value: pairs[i+1]})
	}
	return items
}

// guest is a directory standing for the file system of a guest, in which boot hooks are run
// with the commands that would change the system replaced by stand-ins.
type guest struct {
	t    *testing.T
	root string
}

func newGuest(t *testing.T) guest {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no shell to run the boot hook with")
	}
	return guest{t: t, root: t.TempDir()}
}

// boot runs a boot hook as cloud-init would at one boot.
func (g guest) boot(hook string) {
	g.t.Helper()
	if !strings.HasPrefix(hook, boothookHeader+"\n#!/bin/sh\n") {
		g.t.Fatalf("not a boot hook:\n%s", hook)
	}
	standIns := `
id() { [ -d "` + g.root + `/home/$1" ]; }
useradd() { for login; do :; done; mkdir -p "` + g.root + `/home/$login"; }
getent() { [ -d "` + g.root + `/home/$2" ] && echo "$2:x:1000:1000::` + g.root + `/home/$2:/bin/bash"; }
chown() { :; }
`
	script := standIns + strings.NewReplacer("/var/lib/", g.root+"/var/lib/", "/etc/sudoers.d/", g.root+"/etc/sudoers.d/").Replace(hook)
	if err := os.MkdirAll(filepath.Join(g.root, "etc", "sudoers.d"), 0o700); err != nil {
		g.t.Fatal(err)
	}
	path := filepath.Join(g.root, "hook.sh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		g.t.Fatal(err)
	}
	if output, err := exec.Command("sh", "-eu", path).CombinedOutput(); err != nil {
		g.t.Fatalf("the boot hook failed: %v\n%s", err, output)
	}
}

func (g guest) read(path string) string {
	raw, err := os.ReadFile(filepath.Join(g.root, path))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(raw)
}

func (g guest) exists(path string) bool {
	_, err := os.Stat(filepath.Join(g.root, path))
	return err == nil
}

func TestRenderUserDataKeys(t *testing.T) {
	g := newGuest(t)
	keys := "alice:" + aliceKey + "\nbob:" + bobKey + "\n\n  alice:" + aliceKey2 + "\nnot a key line\nRoot User:ssh-rsa AAAA\n:ssh-rsa AAAA\ncarol:\n"
	g.boot(RenderUserData(metadata(MetadataSSHKeys, keys)))
	if got := g.read("home/alice/.ssh/authorized_keys"); got != aliceKey+"\n"+aliceKey2+"\n" {
		t.Errorf("keys of alice: %q", got)
	}
	if got := g.read("home/bob/.ssh/authorized_keys"); got != bobKey+"\n" {
		t.Errorf("keys of bob: %q", got)
	}
	if got := g.read("etc/sudoers.d/90-cloud-in-k8s-alice"); got != "alice ALL=(ALL) NOPASSWD:ALL\n" {
		t.Errorf("sudo rule of alice: %q", got)
	}
	if g.exists("home/carol") || g.exists("var/lib/cloud/scripts/per-boot/startup-script") {
		t.Error("a login without a key got an account, or a startup script appeared")
	}

	// At the next boot, with bob gone from the metadata, his key no longer opens the instance.
	g.boot(RenderUserData(metadata(MetadataSSHKeys, "alice:"+aliceKey)))
	if got := g.read("home/alice/.ssh/authorized_keys"); got != aliceKey+"\n" {
		t.Errorf("keys of alice after the change: %q", got)
	}
	if got := g.read("home/bob/.ssh/authorized_keys"); got != "" || g.exists("etc/sudoers.d/90-cloud-in-k8s-bob") {
		t.Errorf("bob kept access: keys %q", got)
	}
}

func TestRenderUserDataStartupScript(t *testing.T) {
	g := newGuest(t)
	script := "#!/bin/sh\necho \"it's a \\\"test\\\" — déjà vu $HOME `date`\" > /dev/console\nEOF\n"
	g.boot(RenderUserData(metadata(MetadataStartupScript, script)))
	if got := g.read("var/lib/cloud/scripts/per-boot/startup-script"); got != script {
		t.Errorf("startup script: %q", got)
	}
	info, err := os.Stat(filepath.Join(g.root, "var/lib/cloud/scripts/per-boot/startup-script"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the startup script is not executable: %v, %v", info, err)
	}

	g.boot(RenderUserData(metadata(MetadataStartupScript, "echo no shebang\n", MetadataSSHKeys, "alice:"+aliceKey)))
	if got := g.read("var/lib/cloud/scripts/per-boot/startup-script"); got != "#!/bin/bash\necho no shebang\n" {
		t.Errorf("script without an interpreter line: %q", got)
	}
	if got := g.read("home/alice/.ssh/authorized_keys"); got != aliceKey+"\n" {
		t.Errorf("keys next to a script: %q", got)
	}

	// Without the key, the script of the boot before does not run again.
	g.boot(RenderUserData(metadata("enable-oslogin", "TRUE")))
	if g.exists("var/lib/cloud/scripts/per-boot/startup-script") {
		t.Error("a startup script removed from the metadata is still in place")
	}
}

func TestRenderUserDataPassThrough(t *testing.T) {
	own := "#!/bin/sh\necho hello\n"
	if got := RenderUserData(metadata(MetadataUserData, own, "other-key", "x")); got != own {
		t.Errorf("user-data alone must be passed as written, got %q", got)
	}
}

func TestRenderUserDataMultipart(t *testing.T) {
	own := "#cloud-config\npackages:\n  - nginx\n"
	document := RenderUserData(metadata(MetadataUserData, own, MetadataSSHKeys, "alice:"+aliceKey, MetadataStartupScript, "#!/bin/sh\ntrue\n"))
	header, body, _ := strings.Cut(document, "\n\n")
	contentType := strings.TrimPrefix(strings.Split(header, "\n")[0], "Content-Type: ")
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/mixed" {
		t.Fatalf("document type %q: %v", contentType, err)
	}
	reader := multipart.NewReader(strings.NewReader(body), params["boundary"])
	var types, contents []string
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := io.ReadAll(part)
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(encoded), "\n", ""))
		if err != nil {
			t.Fatal(err)
		}
		partType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		types, contents = append(types, partType), append(contents, string(decoded))
	}
	if len(types) != 2 || types[0] != "text/cloud-boothook" || types[1] != "text/cloud-config" {
		t.Fatalf("parts: %v", types)
	}
	if contents[1] != own {
		t.Errorf("the caller's part changed: %q", contents[1])
	}
	g := newGuest(t)
	g.boot(contents[0])
	if got := g.read("home/alice/.ssh/authorized_keys"); got != aliceKey+"\n" {
		t.Errorf("keys from the generated part: %q", got)
	}
	for document, want := range map[string]string{
		"#!/bin/sh\n": "text/x-shellscript", "#cloud-config-archive\n": "text/cloud-config-archive",
		"#include\nhttps://example.test\n": "text/x-include-url", "plain": "text/plain", "#cloud-boothook\n": "text/cloud-boothook",
	} {
		if got := userDataType(document); got != want {
			t.Errorf("type of %q: %s, want %s", document, got, want)
		}
	}
}
