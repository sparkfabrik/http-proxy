package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestComposeRunsPeersServeDirectly(t *testing.T) {
	for _, path := range []string{"../../compose.yml", "../../bin/compose.yml"} {
		t.Run(path, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var compose struct {
				Services map[string]struct {
					Command []string `yaml:"command"`
				}
			}
			if err := yaml.Unmarshal(raw, &compose); err != nil {
				t.Fatal(err)
			}
			if got, want := compose.Services["tailscale_peers"].Command, []string{"/usr/local/bin/peers", "serve"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("command = %v, want direct exec %v", got, want)
			}
		})
	}
}

func TestTraefikEntrypointPersistsDeclarationAndClearsProxyVariables(t *testing.T) {
	const initial = "ce52d34f-0d8c-42d7-a006-ba1069ab5d04"
	const next = "5345e8a5-c16d-4c60-89ea-9fa852068003"
	dir := t.TempDir()
	dynamic := filepath.Join(dir, "dynamic")
	if err := os.Mkdir(dynamic, 0o700); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../build/traefik/entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	uuid := filepath.Join(dir, "uuid")
	localScript := strings.NewReplacer(
		"/traefik/dynamic", dynamic,
		"/traefik/certs", filepath.Join(dir, "certs"),
		"/proc/sys/kernel/random/uuid", uuid,
	).Replace(string(script))
	writePeerFixture(t, uuid, initial+"\n")

	stub := filepath.Join(dir, "traefik")
	if err := os.WriteFile(stub, []byte(`#!/bin/sh
[ "${HTTP_PROXY+x}${http_proxy+x}${HTTPS_PROXY+x}${https_proxy+x}" = "" ]
`), 0o700); err != nil {
		t.Fatal(err)
	}
	// GNU mktemp permits a suffix after the Xs. The Traefik image uses BusyBox.
	mktemp, err := exec.LookPath("mktemp")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE_MKTEMP", mktemp)
	if err := os.WriteFile(filepath.Join(dir, "mktemp"), []byte(`#!/bin/sh
case "$1" in
  *XXXXXX) exec "$FIXTURE_MKTEMP" "$@" ;;
  *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, "http://proxy.test")
	}
	t.Setenv("HTTP_PROXY_TAILSCALE_ENABLED", "true")
	t.Setenv("HTTP_PROXY_NETBIRD_ENABLED", "false")

	for _, source := range []string{initial, next} {
		writePeerFixture(t, uuid, source+"\n")
		cmd := exec.CommandContext(t.Context(), "sh", "-c", localScript)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("entrypoint failed: %v\n%s", err, out)
		}
		id, err := os.ReadFile(filepath.Join(dynamic, "spark-http-proxy-installation-id"))
		if err != nil || strings.TrimSpace(string(id)) != initial {
			t.Fatalf("persisted installation ID = %q, %v", id, err)
		}
		declaration, err := os.ReadFile(filepath.Join(dynamic, "spark-http-proxy-declaration.yaml"))
		if err != nil || !strings.Contains(string(declaration), `X-Spark-Http-Proxy: "`+initial+`"`) {
			t.Fatalf("declaration = %s, %v", declaration, err)
		}
	}
}
