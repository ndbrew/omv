package msb

import "testing"

// A mount removed with msb modify --next-start is only in "active_config" until the VM starts again, and the VM
// still holds the volume. scripts/ci/omv checks that a real msb says so.
func TestParseInspectActiveConfig(t *testing.T) {
	const mount = `{"type": "Named", "name": "a-home-orca", "guest": "/data"}`
	for _, tt := range []struct{ out, config, active string }{
		{`{"config": {"mounts": []}, "active_config": {"mounts": [` + mount + `]}}`, `{"mounts": []}`,
			`{"mounts": [` + mount + `]}`},
		{`{"config": {}, "active_config": null}`, `{}`, ""},
		{`{"config": {}}`, `{}`, ""},
	} {
		config, active, err := parseInspect("b", []byte(tt.out))
		if err != nil || string(config) != tt.config || string(active) != tt.active || (active == nil) != (tt.active == "") {
			t.Errorf("%s: config %q, active %q, %v", tt.out, config, active, err)
		}
	}
	if _, _, err := parseInspect("b", []byte(`{"active_config": {}}`)); err == nil {
		t.Error("accepted output without a config")
	}
}
