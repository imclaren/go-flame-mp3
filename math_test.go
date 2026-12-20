// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import (
	"bufio"
	"bytes"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func exactFMA32(x, y, z float32) float32 {
	f := new(big.Float).SetPrec(2000).SetFloat64(float64(x))
	f.Mul(f, big.NewFloat(float64(y)))
	f.Add(f, big.NewFloat(float64(z)))
	r, _ := f.Float32()
	return r
}

func TestFMA32(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	check := func(x, y, z float32) {
		t.Helper()
		want := exactFMA32(x, y, z)
		if got := fma32(x, y, z); got != want {
			t.Fatalf("fma32(%g, %g, %g) = %g, want %g", x, y, z, got, want)
		}
		if got := softFMA32(x, y, z); got != want {
			t.Fatalf("softFMA32(%g, %g, %g) = %g, want %g", x, y, z, got, want)
		}
	}
	value := func(low, high int) float32 {
		v := float32(math.Ldexp(1+float64(r.Uint32()>>9)/(1<<23), low+r.IntN(high-low+1)))
		if r.IntN(2) == 0 {
			return -v
		}
		return v
	}
	for range 200000 {
		check(value(-20, 20), value(-20, 20), value(-45, 45))
		// Few significant bits give many sums halfway between two values.
		check(value(-3, 3), float32(r.IntN(64)+1)/32, float32(math.Ldexp(1, r.IntN(60)-30)))
		// These results are smaller than a normal float32.
		check(value(-75, -60), value(-75, -60), value(-149, -120))
	}
}

func TestPartitionPoint(t *testing.T) {
	for n := range 70 {
		for k := range n + 1 {
			if got := partitionPoint(n, func(i int) bool { return i < k }); got != k {
				t.Fatalf("partitionPoint(%d) = %d, want %d", n, got, k)
			}
		}
	}
}

// TestNoImplicitFusion checks that the compiler fuses a product and a sum
// only in fma32. Any other fused instruction would make the output depend on
// the processor. The test reads the instructions and does not run them, so
// it covers both processors on any computer.
func TestNoImplicitFusion(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("The go command is not available.")
	}
	for _, target := range [][]string{
		{"GOOS=linux", "GOARCH=arm64"},
		{"GOOS=linux", "GOARCH=amd64", "GOAMD64=v3"},
	} {
		t.Run(strings.Join(target, " "), func(t *testing.T) {
			// The binary of a running test has no symbols, so build another
			// one.
			binary := filepath.Join(t.TempDir(), "flame.test")
			build := exec.Command(goTool, "test", "-c", "-o", binary, ".")
			build.Env = append(append(os.Environ(), "CGO_ENABLED=0"), target...)
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("The test binary cannot be built: %v.\n%s", err, out)
			}
			out, err := exec.Command(goTool, "tool", "objdump", "-s", `go-flame-mp3\.`, binary).Output()
			if err != nil {
				t.Fatalf("The test binary cannot be disassembled: %v.", err)
			}
			found := 0
			lines := bufio.NewScanner(bytes.NewReader(out))
			for lines.Scan() {
				line := lines.Text()
				fused := false
				for _, name := range []string{"FMADD", "FMSUB", "FNMADD", "FNMSUB"} {
					fused = fused || strings.Contains(line, name)
				}
				// The compiler creates no packed operations by itself. The
				// vector code asks for them.
				if !fused || strings.Contains(line, "PS ") {
					continue
				}
				found++
				if !strings.Contains(line, "fma_fused.go") && !strings.Contains(line, "_test.go") {
					t.Errorf("An implicit fused operation was found: %s", strings.TrimSpace(line))
				}
			}
			if found == 0 {
				t.Error("No fused operations were found.")
			}
		})
	}
}
