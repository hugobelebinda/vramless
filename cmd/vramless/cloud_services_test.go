package main

import "testing"

func TestServicesKnowsWSL(t *testing.T) {
	for distro, want := range map[string]bool{"": false, "Ubuntu": true} {
		env := cloudEnv{goos: "linux", getenv: func(k string) string {
			return map[string]string{"WSL_DISTRO_NAME": distro}[k]
		}}
		if got := env.services("/home/me").WSL; got != want {
			t.Errorf("WSL_DISTRO_NAME=%q: WSL = %v, want %v", distro, got, want)
		}
	}
}
