/* Shared C support for the vendored shell parsers.

   Each parser package compiles its own copy through a shim that defines
   GK_PREFIX. The prefix keeps the copies apart in one program. */
#ifndef GK_SUPPORT_H
#define GK_SUPPORT_H

#include <stddef.h>

#define GK_JOIN2(prefix, name) prefix##name
#define GK_JOIN(prefix, name) GK_JOIN2(prefix, name)
#define gk_open GK_JOIN(GK_PREFIX, open)
#define gk_close GK_JOIN(GK_PREFIX, close)
#define gk_clear GK_JOIN(GK_PREFIX, clear)
#define gk_stack_low GK_JOIN(GK_PREFIX, stack_low)
#define gk_run GK_JOIN(GK_PREFIX, run)

/* Node kinds. The Go package shellparser lists the same values in this order. */
enum gk_kind {
    GK_LIST = 1,
    GK_COMMAND,
    GK_ASSIGNMENT,
    GK_AND,
    GK_OR,
    GK_PIPE,
    GK_BACKGROUND,
    GK_NEGATED,
    GK_TIMED,
    GK_COPROCESS,
    GK_SUBSHELL,
    GK_GROUP,
    GK_IF,
    GK_CASE,
    GK_LOOP,
    GK_FUNCTION,
    GK_TEST,
    GK_ARITHMETIC,
    GK_ALWAYS
};

/* Results of a parse. */
enum gk_status { GK_OK = 0, GK_SYNTAX = 1, GK_LIMIT = 2, GK_RESOURCE = 3 };

/* A tree in prefix order. Each node is its kind, its children, and a zero. */
struct gk_output {
    unsigned char *data;
    size_t length;
    size_t capacity;
    int failed;
};

void gk_open(struct gk_output *output, enum gk_kind kind);
void gk_close(struct gk_output *output);
void gk_clear(struct gk_output *output);

/* Report that the current call is near the end of its stack. */
int gk_stack_low(void);

/* Run a function on a new thread that has a fixed stack size and that blocks
   signals. Return zero when the thread cannot start. */
int gk_run(void (*function)(void *), void *argument);

#endif
