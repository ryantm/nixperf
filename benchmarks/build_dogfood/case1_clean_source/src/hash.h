#ifndef HASH_H
#define HASH_H

#include <stddef.h>
#include <stdint.h>

uint64_t fnv1a_64(const uint8_t *data, size_t len);
uint64_t mix_rounds(uint64_t seed, size_t rounds);

#endif
