/* Parse shell text with the Bash parser, and report its structure. This file
   includes the parser source to reset the parser's private state. It does not
   run commands or read the environment. */
#include "prelude.h"

#include "src/y.tab.c"

#include "gk_bash.h"

#define TABLE_SIZE 64

extern HASH_TABLE *shell_function_defs;
extern int parse_and_execute_level;
extern int expaliases_flag, extglob_flag;
void gk_bash_reset_printer(void);

static sigjmp_buf stop_point;
static int stop_status;

void gk_bash_stop(int status) {
    stop_status = status;
    siglongjmp(stop_point, 1);
}

/* Record a call to a function in stubs.c, and end the parse. */
void gk_bash_unsupported(const char *name) {
#ifdef GK_TRACE_STUBS
    fprintf(stderr, "UNSUPPORTED %s\n", name);
#endif
    (void)name;
    gk_bash_stop(GK_RESOURCE);
}

/* Clear every value that the parser keeps between calls. The function runs
   before each parse, and again before gk_bash_free_all frees the memory. */
static void reset(void) {
    gk_bash_reset_printer();
    clear_unwind_protect_list(0);
    shell_input_line = 0;
    shell_input_line_size = shell_input_line_len = shell_input_line_index = 0;
    shell_input_line_property = 0;
    shell_input_line_propsize = 0;
    line_buffer = 0;
    buffer_size = 0;
    token = 0;
    token_buffer_size = 0;
    word_desc_to_read = 0;
    pushed_string_list = 0;
    stream_list = 0;
    global_command = 0;
    memset(&yylval, 0, sizeof(yylval));
    memset(&redir, 0, sizeof(redir));
    memset(&bash_input, 0, sizeof(bash_input));
    memset(&dstack, 0, sizeof(dstack));
    memset(&temp_dstack, 0, sizeof(temp_dstack));
    memset(redir_stack, 0, sizeof(redir_stack));
    shell_variables = global_variables = 0;
    shell_functions = shell_function_defs = 0;
    temporary_env = 0;
    EOF_Reached = 0;
    eof_encountered = 0;
    compoundcmd_top = -1;
    line_number = 0;
    last_command_exit_value = 0;
    parse_and_execute_level = 0;
    interactive = interactive_shell = 0;
    expand_aliases = expaliases_flag = 0;
    shell_eof_token = 0;
    extended_glob = extglob_flag = 0;
    /* Use the defaults from version.c, flags.c, and shell.c. */
    shell_compatibility_level = 53;
    interactive_comments = brace_expansion = no_line_editing = 1;
    default_buffered_input = -1;
    parsing_command = 0;
    current_command_line_count = 0;
    prompt_string_pointer = 0;
    shell_input_line_terminator = 0;
    token_before_that = two_tokens_ago = 0;
    unquoted_backslash = 0;
    cond_token = cond_lineno = arith_for_lineno = 0;
    function_dstart = function_bstart = 0;
    save_dstart = save_bstart = -1;
    yynerrs = 0;
    memset(compoundcmd_lineno, 0, sizeof(compoundcmd_lineno));
    shell_name = "bash";
    reset_parser();
    /* reset_parser adds a newline token. Remove it. */
    token_to_read = 0;
}

static void write_command(struct gk_output *output, COMMAND *command);

static void write_list(struct gk_output *output, COMMAND *command) {
    gk_open(output, GK_LIST);
    write_command(output, command);
    gk_close(output);
}

static void write_leaf(struct gk_output *output, enum gk_kind kind) {
    gk_open(output, kind);
    gk_close(output);
}

/* Write a pipeline stage. A stage can be another pipeline without its own
   status or time flags. */
static void write_stage(struct gk_output *output, COMMAND *command) {
    if (command && command->type == cm_connection &&
        command->value.Connection->connector == '|' &&
        (command->flags & (CMD_INVERT_RETURN | CMD_TIME_PIPELINE)) == 0) {
        write_stage(output, command->value.Connection->first);
        write_stage(output, command->value.Connection->second);
    } else {
        write_command(output, command);
    }
}

static void write_connection(struct gk_output *output, CONNECTION *connection) {
    switch (connection->connector) {
    case AND_AND:
    case OR_OR:
        gk_open(output, connection->connector == AND_AND ? GK_AND : GK_OR);
        write_command(output, connection->first);
        write_command(output, connection->second);
        gk_close(output);
        break;
    case '|':
        gk_open(output, GK_PIPE);
        write_stage(output, connection->first);
        write_stage(output, connection->second);
        gk_close(output);
        break;
    case '&':
        gk_open(output, GK_BACKGROUND);
        write_command(output, connection->first);
        gk_close(output);
        write_command(output, connection->second);
        break;
    default:
        write_command(output, connection->first);
        write_command(output, connection->second);
        break;
    }
}

static void write_simple(struct gk_output *output, SIMPLE_COM *command) {
    WORD_LIST *word;
    int assigns = 0;

    for (word = command->words; word; word = word->next) {
        if ((word->word->flags & W_ASSIGNMENT) == 0) {
            write_leaf(output, GK_COMMAND);
            return;
        }
        assigns = 1;
    }
    write_leaf(output, assigns ? GK_ASSIGNMENT : GK_COMMAND);
}

static void write_plain(struct gk_output *output, COMMAND *command) {
    PATTERN_LIST *clause;
    COMMAND *body;

    switch (command->type) {
    case cm_connection:
        write_connection(output, command->value.Connection);
        break;
    case cm_simple:
        write_simple(output, command->value.Simple);
        break;
    case cm_for:
        gk_open(output, GK_LOOP);
        write_list(output, command->value.For->action);
        gk_close(output);
        break;
    case cm_select:
        gk_open(output, GK_LOOP);
        write_list(output, command->value.Select->action);
        gk_close(output);
        break;
    case cm_arith_for:
        gk_open(output, GK_LOOP);
        write_list(output, command->value.ArithFor->action);
        gk_close(output);
        break;
    case cm_while:
    case cm_until:
        gk_open(output, GK_LOOP);
        write_list(output, command->value.While->test);
        write_list(output, command->value.While->action);
        gk_close(output);
        break;
    case cm_if:
        gk_open(output, GK_IF);
        write_list(output, command->value.If->test);
        write_list(output, command->value.If->true_case);
        if (command->value.If->false_case)
            write_list(output, command->value.If->false_case);
        gk_close(output);
        break;
    case cm_case:
        gk_open(output, GK_CASE);
        for (clause = command->value.Case->clauses; clause; clause = clause->next)
            write_list(output, clause->action);
        gk_close(output);
        break;
    case cm_function_def:
        /* The braces around a function body are part of the definition. */
        body = command->value.Function_def->command;
        if (body && body->type == cm_group) body = body->value.Group->command;
        gk_open(output, GK_FUNCTION);
        write_list(output, body);
        gk_close(output);
        break;
    case cm_group:
        gk_open(output, GK_GROUP);
        write_command(output, command->value.Group->command);
        gk_close(output);
        break;
    case cm_subshell:
        gk_open(output, GK_SUBSHELL);
        write_command(output, command->value.Subshell->command);
        gk_close(output);
        break;
    case cm_coproc:
        gk_open(output, GK_COPROCESS);
        write_command(output, command->value.Coproc->command);
        gk_close(output);
        break;
    case cm_arith:
        write_leaf(output, GK_ARITHMETIC);
        break;
    case cm_cond:
        write_leaf(output, GK_TEST);
        break;
    default:
        gk_bash_stop(GK_RESOURCE);
    }
}

static void write_command(struct gk_output *output, COMMAND *command) {
    int flags;

    if (command == 0) return;
    if (gk_stack_low()) gk_bash_stop(GK_LIMIT);
    flags = command->flags;
    if (flags & CMD_TIME_PIPELINE) gk_open(output, GK_TIMED);
    if (flags & CMD_INVERT_RETURN) gk_open(output, GK_NEGATED);
    write_plain(output, command);
    if (flags & CMD_INVERT_RETURN) gk_close(output);
    if (flags & CMD_TIME_PIPELINE) gk_close(output);
}

struct request {
    const char *text;
    struct gk_output *output;
    int status;
};

/* Parse one complete command at a time until the end of the text. */
static void parse_commands(struct request *request) {
    int flags = SEVAL_NONINT | SEVAL_NOHIST | SEVAL_NOFREE | SEVAL_ONECMD | SEVAL_NOLONGJMP;
    char *rest = savestring(request->text);

    gk_open(request->output, GK_LIST);
    while (*rest) {
        COMMAND *command = 0;
        char *end = 0;
        int length;

        last_command_exit_value = 0;
        length = parse_string(rest, "text", flags, &command, &end);
        if (length <= 0 || last_command_exit_value != 0) {
            request->status = GK_SYNTAX;
            return;
        }
        write_command(request->output, command);
        rest += length;
    }
    gk_close(request->output);
    request->status = GK_OK;
}

static void parse(void *pointer) {
    struct request *volatile request = pointer;

    if (sigsetjmp(stop_point, 0) == 0) {
        reset();
        /* Create empty tables. After a syntax error, Bash writes PIPESTATUS.
           The parser also records each function definition. */
        shell_variables = global_variables = new_var_context((char *)0, 0);
        shell_variables->scope = 0;
        shell_variables->table = hash_create(TABLE_SIZE);
        shell_functions = hash_create(TABLE_SIZE);
        shell_function_defs = hash_create(TABLE_SIZE);
        if (setjmp_nosigs(top_level) == 0)
            parse_commands(request);
        else
            request->status = GK_SYNTAX;
    } else {
        request->status = stop_status;
    }
    if (request->output->failed) request->status = GK_RESOURCE;
    if (sigsetjmp(stop_point, 0) == 0) reset();
    gk_bash_free_all();
}

int gk_bash_parse(const char *text, struct gk_output *output) {
    struct request request = {text, output, GK_RESOURCE};

    if (!gk_run(parse, &request)) return GK_RESOURCE;
    return request.status;
}
