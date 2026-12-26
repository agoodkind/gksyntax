#ifndef GK_BASH_PARSER_H
#define GK_BASH_PARSER_H

#define GK_PREFIX gk_bash_
#include "../internal/csupport/support.h"

/* Parse NUL-terminated text and write its structure. The caller must allow only
   one call at a time and must clear the output. The result is a gk_status. */
int gk_bash_parse(const char *text, struct gk_output *output);

#endif
