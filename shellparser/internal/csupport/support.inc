/* Implementation of support.h. A parser package includes this file once. */
#include "support.h"

#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdlib.h>

/* The parsers use one stack frame set for each nesting level. The guard leaves
   room for the C library and for the frames that return an error. */
#define GK_STACK_SIZE ((size_t)16 * 1024 * 1024)
#define GK_STACK_RESERVE ((size_t)1024 * 1024)

/* The Go caller locks each parser, and one thread at a time uses this value. */
static uintptr_t stack_limit;

struct gk_call {
    void (*function)(void *);
    void *argument;
};

static void put(struct gk_output *output, unsigned char value) {
    if (output->failed) return;
    if (output->length == output->capacity) {
        size_t capacity = output->capacity ? output->capacity * 2 : 256;
        unsigned char *data = realloc(output->data, capacity);
        if (data == NULL) {
            output->failed = 1;
            return;
        }
        output->data = data;
        output->capacity = capacity;
    }
    output->data[output->length++] = value;
}

void gk_open(struct gk_output *output, enum gk_kind kind) {
    put(output, (unsigned char)kind);
}

void gk_close(struct gk_output *output) { put(output, 0); }

void gk_clear(struct gk_output *output) {
    free(output->data);
    output->data = NULL;
    output->length = output->capacity = 0;
}

int gk_stack_low(void) {
    char marker;
    return (uintptr_t)&marker < stack_limit;
}

static void *start(void *pointer) {
    struct gk_call *call = pointer;
    char marker;
    stack_limit = (uintptr_t)&marker - (GK_STACK_SIZE - GK_STACK_RESERVE);
    call->function(call->argument);
    return NULL;
}

int gk_run(void (*function)(void *), void *argument) {
    struct gk_call call = {function, argument};
    pthread_attr_t attributes;
    pthread_t thread;
    sigset_t blocked, previous;
    int started;

    if (pthread_attr_init(&attributes) != 0) return 0;
    if (pthread_attr_setstacksize(&attributes, GK_STACK_SIZE) != 0) {
        pthread_attr_destroy(&attributes);
        return 0;
    }
    /* A new thread inherits this mask. Go handles signals on its own threads. */
    sigfillset(&blocked);
    pthread_sigmask(SIG_SETMASK, &blocked, &previous);
    started = pthread_create(&thread, &attributes, start, &call) == 0;
    pthread_sigmask(SIG_SETMASK, &previous, NULL);
    pthread_attr_destroy(&attributes);
    if (started) pthread_join(thread, NULL);
    return started;
}
