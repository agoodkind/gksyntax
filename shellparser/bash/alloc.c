#include "alloc.h"

#include <stdint.h>

#include "gk_bash.h"

#define REMOVED ((void *)1)
#define INITIAL_CAPACITY 1024

/* An open-addressed set of live blocks. The set is separate from the blocks,
   because Bash also passes memory from the C library to free. */
static void **slots;
static size_t capacity, used;

static size_t home(void *pointer) {
    return (size_t)(((uintptr_t)pointer >> 4) * 11400714819323198485ull) & (capacity - 1);
}

static void insert(void *pointer) {
    size_t i = home(pointer);
    while (slots[i] != NULL && slots[i] != REMOVED) i = (i + 1) & (capacity - 1);
    if (slots[i] == NULL) used++;
    slots[i] = pointer;
}

/* Make room for one more block before the caller allocates it. Every nesting
   level of the parser allocates memory, which makes this the place to check the
   stack. */
static void prepare(void) {
    void **old = slots;
    size_t old_capacity = capacity, i;

    if (gk_stack_low()) gk_bash_stop(GK_LIMIT);
    if ((used + 1) * 2 <= capacity) return;
    capacity = capacity != 0 ? capacity * 2 : INITIAL_CAPACITY;
    slots = calloc(capacity, sizeof(*slots));
    if (slots == NULL) {
        slots = old;
        capacity = old_capacity;
        gk_bash_stop(GK_RESOURCE);
    }
    used = 0;
    for (i = 0; i < old_capacity; i++)
        if (old[i] != NULL && old[i] != REMOVED) insert(old[i]);
    free(old);
}

static void *record(void *pointer) {
    if (pointer == NULL) gk_bash_stop(GK_RESOURCE);
    insert(pointer);
    return pointer;
}

static void forget(void *pointer) {
    size_t i;
    if (pointer == NULL || capacity == 0) return;
    for (i = home(pointer); slots[i] != NULL; i = (i + 1) & (capacity - 1))
        if (slots[i] == pointer) {
            slots[i] = REMOVED;
            return;
        }
}

void *gk_bash_malloc(size_t size) {
    prepare();
    return record(malloc(size != 0 ? size : 1));
}

void *gk_bash_calloc(size_t count, size_t size) {
    prepare();
    return record(calloc(count != 0 ? count : 1, size != 0 ? size : 1));
}

void *gk_bash_realloc(void *pointer, size_t size) {
    void *result;

    prepare();
    result = realloc(pointer, size != 0 ? size : 1);
    if (result == NULL) gk_bash_stop(GK_RESOURCE);
    forget(pointer);
    return record(result);
}

void gk_bash_free(void *pointer) {
    forget(pointer);
    free(pointer);
}

void gk_bash_free_all(void) {
    size_t i;
    for (i = 0; i < capacity; i++)
        if (slots[i] != NULL && slots[i] != REMOVED) free(slots[i]);
    free(slots);
    slots = NULL;
    capacity = used = 0;
}
