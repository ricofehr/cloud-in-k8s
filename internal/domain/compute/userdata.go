package compute

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
)

const (
	boothookHeader = "#cloud-boothook"
	// userDataBoundary separates the parts of a multipart user data document. It holds
	// characters base64 never produces, and callers' parts are sent encoded.
	userDataBoundary = "==cloud-in-k8s-user-data=="
	base64LineLength = 76
	defaultShebang   = "#!/bin/bash"
)

var loginPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// sshKey is one public key of the ssh-keys metadata and the login it authorises.
type sshKey struct {
	login string
	key   string
}

// parseSSHKeys reads the ssh-keys metadata: one "<login>:<public key>" per line. Lines that do
// not have that form, or whose login could not be a Unix account, are ignored, as on Compute.
func parseSSHKeys(raw string) []sshKey {
	var keys []sshKey
	for _, line := range strings.Split(raw, "\n") {
		login, key, found := strings.Cut(strings.TrimSpace(line), ":")
		key = strings.TrimSpace(key)
		if !found || key == "" || !loginPattern.MatchString(login) {
			continue
		}
		keys = append(keys, sshKey{login: login, key: key})
	}
	return keys
}

// encodeLines returns content in base64, wrapped, each line ending with a newline.
func encodeLines(content string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	var lines strings.Builder
	for len(encoded) > base64LineLength {
		lines.WriteString(encoded[:base64LineLength] + "\n")
		encoded = encoded[base64LineLength:]
	}
	if encoded != "" {
		lines.WriteString(encoded + "\n")
	}
	return lines.String()
}

// guestSetup is what the boot hook defines before it applies the metadata: a function that
// gives a login its account and its keys, and the withdrawal of the keys given at an earlier
// boot, so that a key removed from the metadata no longer opens the instance.
const guestSetup = boothookHeader + `
#!/bin/sh
# Written by the platform from the metadata of the instance, and applied at every boot.
state=/var/lib/cloud-in-k8s
startup=/var/lib/cloud/scripts/per-boot/startup-script
mkdir -p "$state" /var/lib/cloud/scripts/per-boot

authorize() {
  login="$1"
  id "$login" >/dev/null 2>&1 || useradd --create-home --shell /bin/bash "$login" || return 0
  home="$(getent passwd "$login" | cut -d: -f6)"
  mkdir -p "$home/.ssh"
  base64 -d >"$home/.ssh/authorized_keys"
  chmod 700 "$home/.ssh"
  chmod 600 "$home/.ssh/authorized_keys"
  chown -R "$login:" "$home/.ssh"
  printf '%s ALL=(ALL) NOPASSWD:ALL\n' "$login" >"/etc/sudoers.d/90-cloud-in-k8s-$login"
  chmod 440 "/etc/sudoers.d/90-cloud-in-k8s-$login"
  echo "$login" >>"$state/logins"
}

if [ -f "$state/logins" ]; then
  while read -r login; do
    home="$(getent passwd "$login" | cut -d: -f6)"
    [ -f "$home/.ssh/authorized_keys" ] && : >"$home/.ssh/authorized_keys"
    rm -f "/etc/sudoers.d/90-cloud-in-k8s-$login"
  done <"$state/logins"
fi
: >"$state/logins"
rm -f "$startup"
`

// bootHook renders the script that applies the ssh-keys and startup-script metadata in the
// guest. cloud-init runs a boot hook at every boot, which is what makes a metadata change take
// effect at the next one; the startup script is left where cloud-init runs scripts at every
// boot, once the network is up. Everything that comes from the metadata is embedded in base64.
func bootHook(keys []sshKey, startupScript string) string {
	var script strings.Builder
	script.WriteString(guestSetup)
	var logins []string
	for _, key := range keys {
		if !slices.Contains(logins, key.login) {
			logins = append(logins, key.login)
		}
	}
	for _, login := range logins {
		var authorized strings.Builder
		for _, key := range keys {
			if key.login == login {
				authorized.WriteString(key.key + "\n")
			}
		}
		script.WriteString("\nauthorize '" + login + "' <<'EOF'\n" + encodeLines(authorized.String()) + "EOF\n")
	}
	if startupScript != "" {
		if !strings.HasPrefix(startupScript, "#!") {
			startupScript = defaultShebang + "\n" + startupScript
		}
		script.WriteString("\nbase64 -d >\"$startup\" <<'EOF'\n" + encodeLines(startupScript) + "EOF\nchmod 755 \"$startup\"\n")
	}
	return script.String()
}

// userDataTypes maps the first line of a user data document to the type cloud-init reads it as.
var userDataTypes = []struct{ prefix, contentType string }{
	{"#cloud-config-archive", "text/cloud-config-archive"},
	{"#cloud-config", "text/cloud-config"},
	{boothookHeader, "text/cloud-boothook"},
	{"#include", "text/x-include-url"},
	{"#!", "text/x-shellscript"},
	{"## template: jinja", "text/jinja2"},
}

func userDataType(document string) string {
	for _, known := range userDataTypes {
		if strings.HasPrefix(document, known.prefix) {
			return known.contentType
		}
	}
	return "text/plain"
}

func mimePart(document string) string {
	return "--" + userDataBoundary + "\n" +
		"Content-Type: " + userDataType(document) + "; charset=\"utf-8\"\n" +
		"MIME-Version: 1.0\n" +
		"Content-Transfer-Encoding: base64\n\n" +
		encodeLines(document)
}

// RenderUserData builds what cloud-init reads at boot from the metadata of an instance.
//
// The ssh-keys and startup-script keys become a boot hook (see bootHook). The user-data key is
// passed as its author wrote it: alone when the instance has neither of the two others, which
// is what an image without cloud-init that only runs a script expects, and otherwise next to
// the boot hook in a multipart document, so that both apply.
func RenderUserData(metadata []MetadataItem) string {
	values := map[string]string{}
	managed := false
	for _, item := range metadata {
		values[item.Key] = item.Value
		managed = managed || item.Key == MetadataSSHKeys || item.Key == MetadataStartupScript
	}
	own := values[MetadataUserData]
	if own != "" && !managed {
		return own
	}
	hook := bootHook(parseSSHKeys(values[MetadataSSHKeys]), values[MetadataStartupScript])
	if own == "" {
		return hook
	}
	return "Content-Type: multipart/mixed; boundary=\"" + userDataBoundary + "\"\nMIME-Version: 1.0\n\n" +
		mimePart(hook) + mimePart(own) + "--" + userDataBoundary + "--\n"
}
