#include "prelude.h"

/* Check the stack each time that the parser asks for a token. */
#undef zshlex
#define zshlex gk_zsh_checked_zshlex

#include "src/Src/parse.c"
