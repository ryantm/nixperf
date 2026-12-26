#include "common.h"
#include <stdio.h>

typedef uint64_t (*kernel_fn)(uint64_t);

int main(void) {
    const kernel_fn kernels[20] = {
        tu_00, tu_01, tu_02, tu_03, tu_04,
        tu_05, tu_06, tu_07, tu_08, tu_09,
        tu_10, tu_11, tu_12, tu_13, tu_14,
        tu_15, tu_16, tu_17, tu_18, tu_19,
    };
    uint64_t acc = 0x243f6a8885a308d3ULL;
    for (int i = 0; i < 20; i++) {
        acc = kernels[i](acc + (uint64_t)i);
    }
    printf("parallel-bench=%016llx\n", (unsigned long long)acc);
    return 0;
}
