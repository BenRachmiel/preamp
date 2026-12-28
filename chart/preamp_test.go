package chart_test

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// render returns the network policies.
func render(t *testing.T, set ...string) string {
	t.Helper()
	return renderFile(t, "networkpolicy.yaml", set...)
}

func renderFile(t *testing.T, template string, set ...string) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not installed")
	}
	args := []string{"template", "rig", "preamp", "--namespace", "music", "--set", "ui.enabled=false", "--set", "secrets.existingSecret=x"}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	out, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v: %s", err, out)
	}
	var docs strings.Builder
	for _, doc := range strings.Split(string(out), "# Source: ") {
		if strings.HasPrefix(doc, "preamp/templates/"+template) {
			docs.WriteString(doc)
		}
	}
	return docs.String()
}

func assertContains(t *testing.T, got string, want bool, substrings ...string) {
	t.Helper()
	for _, s := range substrings {
		if strings.Contains(got, s) != want {
			t.Errorf("contains %q = %v, want %v:\n%s", s, !want, want, got)
		}
	}
}

func TestNetworkPolicyDefault(t *testing.T) {
	got := render(t)
	assertContains(t, got, true, "kind: NetworkPolicy", "port: 4533", "port: 4534", `values: ["rig"]`)
	assertContains(t, got, false, "port: 4180", "CiliumNetworkPolicy")
}

func TestNetworkPolicyWithUI(t *testing.T) {
	got := render(t, "ui.enabled=true", "ui.oauthProxy.issuerURL=https://idp", "ui.oauthProxy.clientID=x",
		"networkPolicy.ciliumDeny=true")
	assertContains(t, got, true, "port: 4180", `port: "8080"`)
}

func TestNetworkPolicyCiliumDeny(t *testing.T) {
	got := render(t, "networkPolicy.ciliumDeny=true")
	assertContains(t, got, true, "kind: CiliumNetworkPolicy", "ingressDeny:", `values: ["music"]`, `port: "4534"`)
	assertContains(t, got, false, `port: "4533"`, `port: "8080"`)
}

func TestNetworkPolicyNoAdminClients(t *testing.T) {
	got := render(t, "networkPolicy.adminClients=null", "networkPolicy.ciliumDeny=true")
	assertContains(t, got, true, "fromEntities: [all]")
	assertContains(t, got, false, "port: 4534")
}

func TestNetworkPolicyDisabled(t *testing.T) {
	if got := render(t, "networkPolicy.enabled=false"); got != "" {
		t.Errorf("rendered a policy:\n%s", got)
	}
}

// preamp believes the identity headers, so the sidecar must set each itself.
func TestUIPassesOnNoIdentityFromTheVisitor(t *testing.T) {
	conf, err := os.ReadFile("../ui/nginx.conf")
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Remote-User", "Remote-Name", "Remote-Email"} {
		set := regexp.MustCompile(`proxy_set_header ` + header + ` \$http_x_forwarded_\w+;`)
		assertContains(t, string(set.Find(conf)), true, header)
	}
}

func TestScanExclude(t *testing.T) {
	assertContains(t, renderFile(t, "deployment.yaml"), false, "PREAMP_SCAN_EXCLUDE", "PREAMP_OPEN")
	got := renderFile(t, "deployment.yaml", "config.scanExclude={_slskd}", "config.open=true")
	assertContains(t, got, true, "PREAMP_SCAN_EXCLUDE", `value: "_slskd"`, "PREAMP_OPEN")
}

func TestDevCredentialsKeepAuthentication(t *testing.T) {
	got := renderFile(t, "deployment.yaml", "devCredentials.username=me", "devCredentials.password=pw")
	assertContains(t, got, true, "PREAMP_DEV_USERNAME", "PREAMP_DEV_PASSWORD", "PREAMP_ENCRYPTION_KEY")
	assertContains(t, got, false, "PREAMP_NO_AUTH")
}
