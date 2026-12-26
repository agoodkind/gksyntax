/* Replace the few functions of the running shell that parsing uses. The package
   leaves out the Bash files that run commands, jobs, and traps. */
#include "prelude.h"

#include "config.h"

#include "bashtypes.h"

#include <stdarg.h>
#include <string.h>

#include "bashansi.h"
#include "shell.h"
#include "execute_cmd.h"
#include "jobs.h"
#include "trap.h"
#include "bashhist.h"
#include "builtins.h"
#include "builtins/common.h"

#include "gk_bash.h"

/* Bash prints messages with these functions. A caller of this package receives
   an error value instead. */
void parser_error(int line, const char *format, ...) { (void)line, (void)format; }
void internal_warning(const char *format, ...) { (void)format; }
void internal_error(const char *format, ...) { (void)format; }
void report_error(const char *format, ...) { (void)format; }
void command_error(const char *function, int code, int error, int flags) {
    gk_bash_stop(GK_RESOURCE);
}
void fatal_error(const char *format, ...) { gk_bash_stop(GK_RESOURCE); }
void programming_error(const char *format, ...) { gk_bash_stop(GK_RESOURCE); }

/* Bash exits here when text exceeds a fixed parser limit. */
void exit_shell(int status) { gk_bash_stop(GK_LIMIT); }

void jump_to_top_level(int value) { sh_longjmp(top_level, value); }
void top_level_cleanup(void) {}

void set_exit_status(int status) {
    last_command_exit_value = status;
    set_pipestatus_from_exit(status);
}

/* A running shell handles signals and finished jobs between commands. */
void run_pending_traps(void) {}
void cleanup_dead_jobs(void) {}
void coproc_reap(void) {}
void bash_history_disable(void) {}
int executing_line_number(void) { return 0; }

/* The parser reads an array value, such as x=(1 2), as an argument of these
   builtins. The list matches assignment_builtins in builtins/mkbuiltins.c. */
struct builtin *builtin_address_internal(const char *name, int disabled_okay) {
    static const char *const names[] = {"alias", "declare", "export", "local",
                                        "readonly", "typeset"};
    static struct builtin assignment;
    size_t i;

    assignment.flags = ASSIGNMENT_BUILTIN;
    for (i = 0; i < sizeof(names) / sizeof(names[0]); i++)
        if (strcmp(name, names[i]) == 0) return &assignment;
    return 0;
}

/* A byte search is correct for ASCII characters in UTF-8 text. */
#undef mbschr
char *gk_bash_mbschr(const char *text, int character) {
    return strchr(text, character);
}
