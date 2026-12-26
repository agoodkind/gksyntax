/* Allocation functions for the vendored Bash code.

   The Bash parser does not free a partly built command after a syntax error.
   These functions record each live block, and gk_bash_free_all releases the
   blocks that a parse leaves. */
#ifndef GK_BASH_ALLOC_H
#define GK_BASH_ALLOC_H

#include <stdlib.h>

void *gk_bash_malloc(size_t size);
void *gk_bash_calloc(size_t count, size_t size);
void *gk_bash_realloc(void *pointer, size_t size);
void gk_bash_free(void *pointer);
void gk_bash_free_all(void);

/* End the current parse with a gk_status. This function does not return. */
void gk_bash_stop(int status);

#endif
