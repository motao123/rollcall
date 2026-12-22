// Trampolines to the libSystem symbols imported in mach_darwin.go.
// The same text assembles for darwin/amd64 and darwin/arm64.
#include "textflag.h"

TEXT libc_mach_host_self_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_mach_host_self(SB)

GLOBL ·libcMachHostSelfTrampolineAddr(SB), RODATA, $8
DATA ·libcMachHostSelfTrampolineAddr(SB)/8, $libc_mach_host_self_trampoline<>(SB)

TEXT libc_host_statistics_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_host_statistics(SB)

GLOBL ·libcHostStatisticsTrampolineAddr(SB), RODATA, $8
DATA ·libcHostStatisticsTrampolineAddr(SB)/8, $libc_host_statistics_trampoline<>(SB)
