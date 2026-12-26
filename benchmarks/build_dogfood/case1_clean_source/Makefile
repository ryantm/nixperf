CC ?= gcc
CFLAGS ?= -O2 -Wall -Wextra -fno-ident

all: hashcheck

hashcheck: src/main.o src/hash.o
	$(CC) $(CFLAGS) -o $@ src/main.o src/hash.o

src/%.o: src/%.c src/hash.h
	$(CC) $(CFLAGS) -c -o $@ $<

clean:
	rm -f hashcheck src/*.o

.PHONY: all clean
