#ifndef COMMON_H
#define COMMON_H

#include <stdint.h>

#define MIX_STEP(a, b, c, d, k) do { \
    a += b + (uint64_t)(k); \
    d ^= a; d = (d << 32) | (d >> 32); \
    c += d; \
    b ^= c; b = (b << 24) | (b >> 40); \
    a += b + ((uint64_t)(k) * 0x9e3779b97f4a7c15ULL); \
    d ^= a; d = (d << 16) | (d >> 48); \
    c += d; \
    b ^= c; b = (b << 63) | (b >> 1); \
} while (0)

#define MIX_BLOCK(a, b, c, d, base) \
    MIX_STEP(a, b, c, d, (base) + 1); \
    MIX_STEP(b, c, d, a, (base) + 2); \
    MIX_STEP(c, d, a, b, (base) + 3); \
    MIX_STEP(d, a, b, c, (base) + 4); \
    MIX_STEP(a, c, b, d, (base) + 5); \
    MIX_STEP(b, d, c, a, (base) + 6); \
    MIX_STEP(c, a, d, b, (base) + 7); \
    MIX_STEP(d, b, a, c, (base) + 8)

#define MIX_CHUNK(a, b, c, d, base) \
    MIX_BLOCK(a, b, c, d, (base) + 0); \
    MIX_BLOCK(a, b, c, d, (base) + 8); \
    MIX_BLOCK(a, b, c, d, (base) + 16); \
    MIX_BLOCK(a, b, c, d, (base) + 24); \
    MIX_BLOCK(a, b, c, d, (base) + 32); \
    MIX_BLOCK(a, b, c, d, (base) + 40); \
    MIX_BLOCK(a, b, c, d, (base) + 48); \
    MIX_BLOCK(a, b, c, d, (base) + 56)

#define DEFINE_TU_KERNEL(NAME, SEED) \
static __attribute__((noinline)) uint64_t NAME##_stage(uint64_t x, uint64_t y, uint64_t z, uint64_t w) { \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 0); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 64); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 128); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 192); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 256); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 320); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 384); \
    MIX_CHUNK(x, y, z, w, (SEED) * 1024 + 448); \
    return x ^ y ^ z ^ w; \
} \
uint64_t NAME(uint64_t input) { \
    uint64_t acc = input ^ (0x517cc1b727220a95ULL * (uint64_t)((SEED) + 1)); \
    for (uint64_t r = 0; r < 16; r++) { \
        acc = NAME##_stage(acc, acc + r + 1, acc ^ (r * 31ULL), (uint64_t)(SEED) + r); \
    } \
    return acc; \
}

uint64_t tu_00(uint64_t input);
uint64_t tu_01(uint64_t input);
uint64_t tu_02(uint64_t input);
uint64_t tu_03(uint64_t input);
uint64_t tu_04(uint64_t input);
uint64_t tu_05(uint64_t input);
uint64_t tu_06(uint64_t input);
uint64_t tu_07(uint64_t input);
uint64_t tu_08(uint64_t input);
uint64_t tu_09(uint64_t input);
uint64_t tu_10(uint64_t input);
uint64_t tu_11(uint64_t input);
uint64_t tu_12(uint64_t input);
uint64_t tu_13(uint64_t input);
uint64_t tu_14(uint64_t input);
uint64_t tu_15(uint64_t input);
uint64_t tu_16(uint64_t input);
uint64_t tu_17(uint64_t input);
uint64_t tu_18(uint64_t input);
uint64_t tu_19(uint64_t input);

#endif
