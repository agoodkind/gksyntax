/* Select the Zsh configuration for the target system. scripts/vendor-shell-parsers.sh
   generates each src/config_*.h file with the upstream configure script. */
#if defined(__APPLE__)
#include "src/config_darwin.h"
#elif defined(__linux__)
#include "src/config_linux.h"
#else
#error "The Zsh parser supports macOS and Linux."
#endif

/* The parser does not use a terminal or convert character sets. Without these
   definitions, a build does not need the ncurses or iconv libraries. */
#undef HAVE_CURSES_H
#undef HAVE_NCURSES_H
#undef HAVE_NCURSES_NCURSES_H
#undef HAVE_NCURSESW_NCURSES_H
#undef HAVE_NCURSES_TERM_H
#undef HAVE_NCURSESW_TERM_H
#undef HAVE_TERM_H
#undef HAVE_TERMCAP_H
#undef ZSH_HAVE_CURSES_H
#undef ZSH_HAVE_TERM_H
#undef HAVE_ICONV
#undef HAVE_SETUPTERM
