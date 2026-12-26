#include "hash.h"
#include <stdio.h>
#include <string.h>

int main(void) {
    const char *vectors[] = {
        "nixperf-build-dogfood",
        "bld001-clean-source-parity",
        "deterministic-output-check",
    };
    uint64_t acc = 0;
    for (size_t i = 0; i < sizeof(vectors) / sizeof(vectors[0]); i++) {
        uint64_t h = fnv1a_64((const uint8_t *)vectors[i], strlen(vectors[i]));
        acc ^= mix_rounds(h + (uint64_t)i, 64);
    }
    printf("hashcheck=%016llx\n", (unsigned long long)acc);
    return 0;
}
