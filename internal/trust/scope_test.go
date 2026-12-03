package trust

import (
	"reflect"
	"testing"
)

func scopeConfig(t *testing.T, drivers string) Config {
	t.Helper()
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\ndrivers:\n" + drivers))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

const scopeDrivers = `  - name: api
    kind: http
    flow: e2e/api.yaml
  - name: screen
    kind: command
    run: [test]
  - name: unit
    kind: command
    run: [unit]
`

func scopeMap() *FeatureMap {
	return &FeatureMap{Version: 1, Roots: []string{"src"}, Features: []MappedFeature{
		{Name: "api", Paths: []string{"src/api/**"}, Drivers: []string{"api", "unit"}},
		{Name: "screen", Paths: []string{"src/screen/**"}, Drivers: []string{"screen"}},
	}}
}

func TestAffectedDrivers(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	for _, tc := range []struct {
		name    string
		changed []string
		want    []string
	}{
		{"feature paths select their drivers", []string{"src/api/router.py"}, []string{"api", "unit"}},
		{"other feature", []string{"src/screen/Home.kt"}, []string{"screen"}},
		{"both features keep config order", []string{"src/screen/Home.kt", "src/api/x.py"}, []string{"api", "screen", "unit"}},
		{"changed flow file selects its driver", []string{"e2e/api.yaml"}, []string{"api"}},
		{"unmapped change selects nothing", []string{"README.md"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := AffectedDrivers(cfg, scopeMap(), scopeMap(), cfg.Drivers, tc.changed)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("AffectedDrivers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAffectedDriversNewOrChangedDriver(t *testing.T) {
	base := scopeConfig(t, scopeDrivers)
	current := scopeConfig(t, scopeDrivers+"  - name: extra\n    kind: command\n    run: [extra]\n")
	current.Drivers[1].Run = []string{"other"}
	got := AffectedDrivers(current, scopeMap(), scopeMap(), base.Drivers, nil)
	if want := []string{"screen", "extra"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}

func TestAffectedDriversWithoutFeatureMapSelectsEveryDriver(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	got := AffectedDrivers(cfg, nil, nil, cfg.Drivers, []string{"README.md"})
	if want := []string{"api", "screen", "unit"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}

func TestAffectedDriversKeepsDriversTheChangeUnlinks(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	current := scopeMap()
	current.Features[1].Drivers = nil
	got := AffectedDrivers(cfg, current, scopeMap(), cfg.Drivers, []string{"src/screen/Home.kt"})
	if want := []string{"screen"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}

func TestAffectedDriversKeepsDriversOfANarrowedFeature(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	current := scopeMap()
	current.Features[1].Paths = []string{"src/screen/other/**"}
	got := AffectedDrivers(cfg, current, scopeMap(), cfg.Drivers, []string{"README.md"})
	if want := []string{"screen"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}

func TestAffectedDriversWithoutABaseMapSelectsEveryDriver(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	got := AffectedDrivers(cfg, scopeMap(), nil, cfg.Drivers, []string{"README.md"})
	if want := []string{"api", "screen", "unit"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}

func TestAffectedDriversMatchesFolderPaths(t *testing.T) {
	cfg := scopeConfig(t, scopeDrivers)
	m := scopeMap()
	m.Features[1].Paths = []string{"src/screen"}
	got := AffectedDrivers(cfg, m, m, cfg.Drivers, []string{"src/screen/ui/Home.kt"})
	if want := []string{"screen"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("AffectedDrivers = %v, want %v", got, want)
	}
}
