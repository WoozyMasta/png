//go:build amd64 && !purego

package simd

import (
	"os"
	"strings"
)

// CPUID leaf identifiers used to query basic x86 features.
const (
	cpuidLeafMaxBasic      = 0
	cpuidLeafBasicFeatures = 1
)

// cpuidFeatureSSSE3 is the SSSE3 feature bit in CPUID leaf 1 ECX.
const cpuidFeatureSSSE3 = 1 << 9

// pureGo disables all assembly kernels at runtime when PNG_PUREGO=1 is set.
// The purego build tag does the same at compile time.
var pureGo = os.Getenv("PNG_PUREGO") != ""

// hasSSE2 gates the SSE2 kernels (AddInto, SubAndSumAbs).
// SSE2 is baseline on amd64; the only reason to skip it is PNG_PUREGO.
var hasSSE2 = !pureGo

// hasSSSE3 gates the PSHUFB kernels (ExpandRGBToRGBA, CompactRGBAToRGB).
var hasSSSE3 = !pureGo && ssse3Enabled()

// cpuid reads the requested CPUID leaf and subleaf.
func cpuid(leaf, subleaf uint32) (eax, ebx, ecx, edx uint32)

// detectSSSE3 reports whether the CPU supports SSSE3.
func detectSSSE3() bool {
	maxBasicLeaf, _, _, _ := cpuid(cpuidLeafMaxBasic, 0)
	if maxBasicLeaf < cpuidLeafBasicFeatures {
		return false
	}

	_, _, featuresECX, _ := cpuid(cpuidLeafBasicFeatures, 0)

	return featuresECX&cpuidFeatureSSSE3 != 0
}

// ssse3Enabled applies the cpu.all and cpu.ssse3 GODEBUG settings in order.
func ssse3Enabled() bool {
	supported := detectSSSE3()
	enabled := supported

	for setting := range strings.SplitSeq(os.Getenv("GODEBUG"), ",") {
		key, value, ok := strings.Cut(setting, "=")
		if !ok || (value != "on" && value != "off") {
			continue
		}

		if key == "cpu.all" || key == "cpu.ssse3" {
			enabled = supported && value == "on"
		}
	}

	return enabled
}
