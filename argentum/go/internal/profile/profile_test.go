package profile

import (
	"reflect"
	"testing"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
)

func TestGenerateAndValidateAllOSAndLocales(t *testing.T) {
	oses := []string{"windows", "macos", "linux"}
	locales := []string{"en-US", "pt-BR", "de-DE"}

	for _, osName := range oses {
		for _, locale := range locales {
			for _, seed := range []int64{101, 202, 303} {
				cfg, err := Generate(Options{
					OS:       osName,
					Seed:     seed,
					Locale:   locale,
					Timezone: "America/Sao_Paulo",
				})
				if err != nil {
					t.Fatalf("Generate(%s, %s, %d): %v", osName, locale, seed, err)
				}
				if err := Validate(cfg); err != nil {
					t.Fatalf("Validate(%s, %s, %d): %v", osName, locale, seed, err)
				}
			}
		}
	}
}

func TestGenerateDeterminismAndSeedVariation(t *testing.T) {
	p1, err := Generate(Options{OS: "windows", Seed: 133742, Locale: "pt-BR", Timezone: "America/Sao_Paulo"})
	if err != nil {
		t.Fatalf("Generate p1: %v", err)
	}
	p2, err := Generate(Options{OS: "windows", Seed: 133742, Locale: "pt-BR", Timezone: "America/Sao_Paulo"})
	if err != nil {
		t.Fatalf("Generate p2: %v", err)
	}
	if !reflect.DeepEqual(p1, p2) {
		t.Fatalf("expected identical profiles for same seed, got diff:\n%+v\nvs\n%+v", p1, p2)
	}

	p3, err := Generate(Options{OS: "windows", Seed: 999999, Locale: "pt-BR", Timezone: "America/Sao_Paulo"})
	if err != nil {
		t.Fatalf("Generate p3: %v", err)
	}
	if p1.Canvas.Seed == p3.Canvas.Seed || p1.Audio.Seed == p3.Audio.Seed {
		t.Fatalf("expected different seeds for p1 vs p3")
	}
}

func TestGenerateUnsupportedOSReturnsError(t *testing.T) {
	if _, err := Generate(Options{OS: "solaris", Seed: 1}); err == nil {
		t.Fatal("expected error for unsupported OS")
	}
}

func TestValidateDetectsInconsistencies(t *testing.T) {
	base, err := Generate(Options{OS: "windows", Seed: 42})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	cases := []struct {
		name   string
		mutate func()
	}{
		{"platform_mismatch", func() {
			c := base
			c.ClientHints.Platform = "Linux"
			if Validate(c) == nil {
				t.Error("expected platform mismatch error")
			}
		}},
		{"gpu_mismatch", func() {
			c := base
			c.WebGL.Vendor = "Google Inc. (NVIDIA)"
			c.WebGPU.Vendor = "amd"
			if Validate(c) == nil {
				t.Error("expected webgl/webgpu mismatch error")
			}
		}},
		{"linux_font_in_windows", func() {
			c := base
			c.Fonts.Allowlist = append(append([]string(nil), base.Fonts.Allowlist...), "Liberation Sans")
			if Validate(c) == nil {
				t.Error("expected linux font leak error")
			}
		}},
		{"argentum_brand_leak", func() {
			c := base
			c.ClientHints.Brands = append(append([]config.BrandVersion(nil), base.ClientHints.Brands...), config.BrandVersion{Brand: "Argentum", Version: "159"})
			if Validate(c) == nil {
				t.Error("expected forbidden brand error")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.mutate() })
	}
}
