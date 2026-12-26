/* Select the Bash configuration for the target system.
   scripts/vendor-shell-parsers.sh generates each src/config_*.h file with the
   upstream configure script. */
#if defined(__APPLE__)
#include "src/config_darwin.h"
#elif defined(__linux__)
#include "src/config_linux.h"
#else
#error "The Bash parser supports macOS and Linux."
#endif

/* The generated Linux file comes from an arm64 system, where char is unsigned.
   On x86, char is signed. */
#if defined(__x86_64__)
#undef __CHAR_UNSIGNED__
#endif

/* The generated Linux file comes from a C23 compiler, where bool is a keyword.
   This package compiles as C17, and Bash then includes stdbool.h. */
#undef HAVE_C_BOOL

/* The parser does not convert character sets. Without this definition, a build
   does not need the iconv library. */
#undef HAVE_ICONV
