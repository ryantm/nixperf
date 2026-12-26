CC ?= gcc
CFLAGS ?= -O2 -Wall -Wextra -fno-ident

SRCS := src/main.c $(sort $(wildcard src/tu_*.c))
OBJS := $(SRCS:.c=.o)

all: parallel-bench

parallel-bench: $(OBJS)
	$(CC) $(CFLAGS) -o $@ $(OBJS)

src/%.o: src/%.c src/common.h
	$(CC) $(CFLAGS) -c -o $@ $<

clean:
	rm -f parallel-bench src/*.o

.PHONY: all clean
