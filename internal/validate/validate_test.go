package validate

import "testing"

func fields(errs []FieldError) map[string]bool {
	m := map[string]bool{}
	for _, e := range errs {
		m[e.Field] = true
	}
	return m
}

func TestDefaultConfigIsValid(t *testing.T) {
	if _, errs := Validate([]byte(DefaultConfig)); len(errs) != 0 {
		t.Fatalf("default config must be valid, got %v", errs)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		in   string
		bad  []string // expected invalid fields; empty means valid
	}{
		{"example from brief", `{"capture_interval_s":30,"light_mode":"auto","upload_bandwidth_kbps":512,"night_mode":{"enabled":true,"start":"22:00","end":"05:00"}}`, nil},
		{"interval too low", `{"capture_interval_s":4,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, []string{"capture_interval_s"}},
		{"interval too high", `{"capture_interval_s":3601,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, []string{"capture_interval_s"}},
		{"interval boundaries ok", `{"capture_interval_s":5,"light_mode":"off","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, nil},
		{"interval not integer", `{"capture_interval_s":30.5,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, []string{"capture_interval_s"}},
		{"interval string", `{"capture_interval_s":"30","light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, []string{"capture_interval_s"}},
		{"bad light mode", `{"capture_interval_s":30,"light_mode":"dim","upload_bandwidth_kbps":1,"night_mode":{"enabled":false}}`, []string{"light_mode"}},
		{"missing fields", `{}`, []string{"capture_interval_s", "light_mode", "upload_bandwidth_kbps", "night_mode"}},
		{"unknown field", `{"capture_interval_s":30,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":false},"foo":1}`, []string{"foo"}},
		{"bad time", `{"capture_interval_s":30,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":true,"start":"25:00","end":"05:00"}}`, []string{"night_mode.start"}},
		{"enabled needs times", `{"capture_interval_s":30,"light_mode":"on","upload_bandwidth_kbps":1,"night_mode":{"enabled":true}}`, []string{"night_mode.start", "night_mode.end"}},
		{"not an object", `[1,2]`, []string{"$"}},
		{"null", `null`, []string{"$"}},
		{"empty", ``, []string{"$"}},
		{"trailing data", `{"a":1} {"b":2}`, []string{"$"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, errs := Validate([]byte(tc.in))
			got := fields(errs)
			if len(tc.bad) == 0 {
				if len(errs) != 0 || out == nil {
					t.Fatalf("expected valid, got %v", errs)
				}
				return
			}
			if len(got) != len(tc.bad) {
				t.Fatalf("expected invalid fields %v, got %v", tc.bad, errs)
			}
			for _, f := range tc.bad {
				if !got[f] {
					t.Fatalf("expected error on %q, got %v", f, errs)
				}
			}
		})
	}
}

func TestValidateCompacts(t *testing.T) {
	out, errs := Validate([]byte("{\n \"capture_interval_s\": 30,\n \"light_mode\": \"on\",\n \"upload_bandwidth_kbps\": 5,\n \"night_mode\": {\"enabled\": false}\n}"))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if want := `{"capture_interval_s":30,"light_mode":"on","upload_bandwidth_kbps":5,"night_mode":{"enabled":false}}`; string(out) != want {
		t.Fatalf("got %s", out)
	}
}
