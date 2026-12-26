/* Every unit in this package includes this file first. */
#ifndef GK_BASH_PRELUDE_H
#define GK_BASH_PRELUDE_H

/* Give each global symbol a gk_bash_ prefix. The names then cannot conflict
   with the Zsh parser or with another library. */
#include "names.h"

#define HAVE_CONFIG_H 1
#define SHELL 1
#define PROGRAM "bash"
#define PACKAGE "bash"
#define CONF_HOSTTYPE "unknown"
#define CONF_OSTYPE "unknown"
#define CONF_MACHTYPE "unknown"
#define CONF_VENDOR "unknown"
#define LOCALEDIR ""
#if defined(__APPLE__)
#define MACOSX 1
#endif
#if defined(__linux__) && !defined(_GNU_SOURCE)
#define _GNU_SOURCE 1
#endif

/* Track every allocation. The parser wrapper frees all of them after a parse. */
#include "alloc.h"
#define malloc gk_bash_malloc
#define calloc gk_bash_calloc
#define realloc gk_bash_realloc
#define free gk_bash_free

#endif
