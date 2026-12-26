/* Compile the Bash command printer. The parser uses it to rebuild the text of
   each command substitution. */
#include "prelude.h"

#include "src/print_cmd.c"

/* Clear the printer's private state. */
void gk_bash_reset_printer(void) {
    the_printed_command = 0;
    the_printed_command_size = 0;
    command_string_index = 0;
    indentation_string = 0;
    indentation_size = 0;
    indentation = 0;
    indentation_amount = 4;
    inside_function_def = 0;
    skip_this_indent = 0;
    was_heredoc = 0;
    printing_connection = 0;
    printing_comsub = 0;
    deferred_heredocs = 0;
    group_command_nesting = 0;
}
