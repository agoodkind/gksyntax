/* Parse shell text with the Zsh lexer and parser, and report its structure.
   This file does not run commands or read Zsh startup files. */
#include "prelude.h"

#include "zsh.mdh"

#include "gk_zsh.h"

/* A region of word code. Every read checks the region before it uses a word. */
struct reader {
    Wordcode words;
    size_t end;
    struct gk_output *output;
    int bad;
};

static int stack_exhausted;
static int unsupported;

/* Record a call to a function in stubs.c. The parse then returns an error. */
void gk_zsh_unsupported(const char *name) {
#ifdef GK_TRACE_STUBS
    fprintf(stderr, "UNSUPPORTED %s\n", name);
#endif
    (void)name;
    unsupported = 1;
    tok = LEXERR;
    errflag |= ERRFLAG_ERROR;
}

/* The parser calls the lexer at every nesting level. Report a lexer error when
   the stack is nearly full, and let the parser return through its own error
   paths. */
#undef zshlex
void gk_zsh_zshlex(void);
void gk_zsh_checked_zshlex(void) {
    if (stack_exhausted || gk_stack_low()) {
        stack_exhausted = 1;
        tok = LEXERR;
        errflag |= ERRFLAG_ERROR;
        return;
    }
    gk_zsh_zshlex();
}

/* Create only the tables that the lexer and parser read. */
static void initialize(void) {
    static int initialized;
    int token;

    if (initialized) return;
    initialized = 1;
    typtab['\0'] |= IMETA;
    typtab[STOUC(Meta)] |= IMETA;
    typtab[STOUC(Marker)] |= IMETA;
    for (token = (int)STOUC(Pound); token <= (int)STOUC(Nularg); token++)
        typtab[token] |= ITOK | IMETA;

    createoptiontable();
    emulation = EMULATE_ZSH;
    installemulation(emulation, opts);
    opts[ALIASESOPT] = 0;
    opts[BANGHIST] = 0;
    opts[INTERACTIVE] = 0;
    opts[EXECOPT] = 0;
    noaliases = 1;
    /* Value 2 stops the parser from printing messages. */
    noerrs = 2;

    init_eprog();
    cmdstack = (unsigned char *)zalloc(CMDSTACKSZ);
    cmdsp = 0;
    nulstring[0] = Nularg;
    bangchar = '!';
    hashchar = '#';
    hatchar = '^';
    ifs = ztrdup(DEFAULT_IFS);
    wordchars = ztrdup(DEFAULT_WORDCHARS);
    bufstack = znewlinklist();
    inittyptab();
    initlextabs();
    createreswdtable();
    createaliastables();
}

/* Follow parse_string in the Zsh source file exec.c. */
static Eprog parse_text(char *text) {
    Eprog program;

    zcontext_save();
    inpush(text, INP_LINENO, NULL);
    strinbeg(0);
    lineno = 1;
    program = parse_list();
    strinend();
    inpop();
    if (errflag) program = NULL;
    zcontext_restore();
    return program;
}

static wordcode word(struct reader *reader, size_t at) {
    if (at >= reader->end) {
        reader->bad = 1;
        return WCB_END();
    }
    return reader->words[at];
}

/* Return the position after a skip, or mark the program as bad. */
static size_t after(struct reader *reader, size_t at, size_t skip) {
    if (at > reader->end || skip > reader->end - at) {
        reader->bad = 1;
        return reader->end;
    }
    return at + skip;
}

static int stopped(struct reader *reader) {
    if (gk_stack_low()) {
        stack_exhausted = 1;
        reader->bad = 1;
    }
    return reader->bad;
}

static size_t read_command(struct reader *reader, size_t at);
static size_t read_statements(struct reader *reader, size_t at);

static size_t read_list(struct reader *reader, size_t at) {
    gk_open(reader->output, GK_LIST);
    at = read_statements(reader, at);
    gk_close(reader->output);
    return at;
}

static void read_pipeline(struct reader *reader, size_t at) {
    wordcode code = word(reader, at);
    int is_pipe;

    if (stopped(reader)) return;
    if (wc_code(code) != WC_PIPE) {
        reader->bad = 1;
        return;
    }
    is_pipe = WC_PIPE_TYPE(code) == WC_PIPE_MID;
    if (is_pipe) gk_open(reader->output, GK_PIPE);
    while (!reader->bad && WC_PIPE_TYPE(code) == WC_PIPE_MID) {
        size_t next = after(reader, at + 1, word(reader, at + 1));
        read_command(reader, at + 2);
        at = next;
        code = word(reader, at);
        if (wc_code(code) != WC_PIPE) reader->bad = 1;
    }
    if (!reader->bad) read_command(reader, at + 1);
    if (is_pipe) gk_close(reader->output);
}

/* Read the pipeline that follows a sublist code. */
static void read_sublist_body(struct reader *reader, size_t at) {
    wordcode code = word(reader, at);
    int flags = WC_SUBLIST_FLAGS(code);

    if (stopped(reader)) return;
    if (flags & WC_SUBLIST_NOT) gk_open(reader->output, GK_NEGATED);
    if (flags & WC_SUBLIST_COPROC) gk_open(reader->output, GK_COPROCESS);
    if (WC_SUBLIST_SKIP(code) == 0) {
        /* "!" and "coproc" can appear without a command. */
        gk_open(reader->output, GK_COMMAND);
        gk_close(reader->output);
    } else if (flags & WC_SUBLIST_SIMPLE) {
        read_command(reader, at + 2);
    } else {
        read_pipeline(reader, at + 1);
    }
    if (flags & WC_SUBLIST_COPROC) gk_close(reader->output);
    if (flags & WC_SUBLIST_NOT) gk_close(reader->output);
}

/* Read a chain of pipelines joined by && and ||. Both operators have the same
   precedence and group from the left. */
static size_t read_sublist(struct reader *reader, size_t at) {
    size_t position = at, operators = 0, opened;
    unsigned char *kinds = NULL;

    for (;;) {
        wordcode code = word(reader, position);
        int type = WC_SUBLIST_TYPE(code);
        if (reader->bad || wc_code(code) != WC_SUBLIST) {
            reader->bad = 1;
            break;
        }
        position = after(reader, position + 1, WC_SUBLIST_SKIP(code));
        if (type == WC_SUBLIST_END) break;
        if ((operators & 63) == 0) {
            unsigned char *larger = realloc(kinds, operators + 64);
            if (larger == NULL) {
                reader->bad = 1;
                break;
            }
            kinds = larger;
        }
        kinds[operators++] = type == WC_SUBLIST_AND ? GK_AND : GK_OR;
    }
    if (!reader->bad) {
        for (opened = operators; opened > 0; opened--)
            gk_open(reader->output, kinds[opened - 1]);
        for (opened = 0; opened <= operators && !reader->bad; opened++) {
            read_sublist_body(reader, at);
            at = after(reader, at + 1, WC_SUBLIST_SKIP(word(reader, at)));
            if (opened > 0) gk_close(reader->output);
        }
    }
    free(kinds);
    return position;
}

static size_t read_statements(struct reader *reader, size_t at) {
    for (;;) {
        wordcode code = word(reader, at);
        int type = WC_LIST_TYPE(code);

        if (stopped(reader)) return at;
        if (wc_code(code) == WC_END) return at + 1;
        if (wc_code(code) != WC_LIST) {
            reader->bad = 1;
            return at;
        }
        if (type & Z_ASYNC) gk_open(reader->output, GK_BACKGROUND);
        if (type & Z_SIMPLE)
            at = read_command(reader, at + 2);
        else
            at = read_sublist(reader, at + 1);
        if (type & Z_ASYNC) gk_close(reader->output);
        if (reader->bad || (type & Z_END)) return at;
    }
}

/* Read an if statement from one branch to its end. An elif becomes a nested if
   inside an else list, which matches the structure that Bash reports. */
static void read_branches(struct reader *reader, size_t at, size_t end) {
    wordcode code = word(reader, at);
    size_t next = after(reader, at + 1, WC_IF_SKIP(code));

    if (stopped(reader)) return;
    if (wc_code(code) != WC_IF || next > end) {
        reader->bad = 1;
        return;
    }
    if (WC_IF_TYPE(code) == WC_IF_ELSE) {
        read_list(reader, at + 1);
        return;
    }
    gk_open(reader->output, GK_IF);
    at = read_list(reader, at + 1);
    read_list(reader, at);
    if (next < end) {
        int is_else = WC_IF_TYPE(word(reader, next)) == WC_IF_ELSE;
        if (!is_else) gk_open(reader->output, GK_LIST);
        read_branches(reader, next, end);
        if (!is_else) gk_close(reader->output);
    }
    gk_close(reader->output);
}

static size_t read_case(struct reader *reader, size_t at) {
    size_t end = after(reader, at + 1, WC_CASE_SKIP(word(reader, at)));

    gk_open(reader->output, GK_CASE);
    at += 2;
    while (!reader->bad && at < end) {
        wordcode code = word(reader, at);
        size_t next = after(reader, at + 1, WC_CASE_SKIP(code));
        size_t patterns = word(reader, at + 1);
        if (wc_code(code) != WC_CASE || patterns > reader->end) {
            reader->bad = 1;
            break;
        }
        /* Each pattern has a string and a pattern number. */
        read_list(reader, after(reader, at + 2, patterns * 2));
        at = next;
    }
    gk_close(reader->output);
    return end;
}

static size_t read_for(struct reader *reader, size_t at) {
    wordcode code = word(reader, at);
    size_t end = after(reader, at + 1, WC_FOR_SKIP(code));

    if (WC_FOR_TYPE(code) == WC_FOR_COND) {
        at = after(reader, at + 1, 3);
    } else {
        at = after(reader, at + 2, word(reader, at + 1));
        if (WC_FOR_TYPE(code) == WC_FOR_LIST)
            at = after(reader, at + 1, word(reader, at));
    }
    gk_open(reader->output, GK_LOOP);
    read_list(reader, at);
    gk_close(reader->output);
    return end;
}

static size_t read_function(struct reader *reader, size_t at) {
    size_t end = after(reader, at + 1, WC_FUNCDEF_SKIP(word(reader, at)));
    size_t names = word(reader, at + 1);

    gk_open(reader->output, GK_FUNCTION);
    /* The names come before the string offset, string length, pattern count,
       and trace flag. */
    read_list(reader, after(reader, after(reader, at + 2, names), 4));
    gk_close(reader->output);
    /* The arguments of an anonymous function follow its body. */
    if (names == 0) end = after(reader, end, word(reader, end));
    return end;
}

static size_t read_condition(struct reader *reader, size_t at) {
    wordcode code = word(reader, at);
    int type = WC_COND_TYPE(code);

    if (stopped(reader)) return at;
    if (wc_code(code) != WC_COND) {
        reader->bad = 1;
        return at;
    }
    switch (type) {
    case COND_NOT:
        return read_condition(reader, at + 1);
    case COND_AND:
    case COND_OR:
        return read_condition(reader, read_condition(reader, at + 1));
    case COND_MOD:
        return after(reader, at + 2, WC_COND_SKIP(code));
    case COND_MODI:
        return after(reader, at + 1, 3);
    case COND_STREQ:
    case COND_STRDEQ:
    case COND_STRNEQ:
        return after(reader, at + 1, 3);
    default:
        return after(reader, at + 1, type < COND_MOD ? 2 : 1);
    }
}

static size_t read_always(struct reader *reader, size_t at) {
    size_t end = after(reader, at + 1, WC_TRY_SKIP(word(reader, at)));
    size_t always = after(reader, at + 2, WC_TRY_SKIP(word(reader, at + 1)));

    gk_open(reader->output, GK_ALWAYS);
    read_list(reader, at + 2);
    read_list(reader, always);
    gk_close(reader->output);
    return end;
}

static size_t read_assignment(struct reader *reader, size_t at) {
    wordcode code = word(reader, at);

    if (WC_ASSIGN_TYPE(code) == WC_ASSIGN_ARRAY)
        return after(reader, at + 2, WC_ASSIGN_NUM(code));
    return after(reader, at + 1, 2);
}

static size_t read_command(struct reader *reader, size_t at) {
    int assigns = 0;
    wordcode code;
    size_t end;

    if (stopped(reader)) return at;
    for (;;) {
        code = word(reader, at);
        if (wc_code(code) == WC_REDIR) {
            at = after(reader, at, WC_REDIR_WORDS(code));
        } else if (wc_code(code) == WC_ASSIGN) {
            at = read_assignment(reader, at);
            assigns = 1;
        } else {
            break;
        }
        if (reader->bad) return at;
    }
    switch (wc_code(code)) {
    case WC_SIMPLE:
        gk_open(reader->output,
                assigns && WC_SIMPLE_ARGC(code) == 0 ? GK_ASSIGNMENT : GK_COMMAND);
        gk_close(reader->output);
        return after(reader, at + 1, WC_SIMPLE_ARGC(code));
    case WC_TYPESET: {
        size_t count;
        gk_open(reader->output, GK_COMMAND);
        gk_close(reader->output);
        at = after(reader, at + 1, WC_TYPESET_ARGC(code));
        count = word(reader, at++);
        while (count-- > 0 && !reader->bad) at = read_assignment(reader, at);
        return at;
    }
    case WC_SUBSH:
    case WC_CURSH:
        end = after(reader, at + 1, WC_SUBSH_SKIP(code));
        gk_open(reader->output, wc_code(code) == WC_SUBSH ? GK_SUBSHELL : GK_GROUP);
        read_statements(reader, at + 2);
        gk_close(reader->output);
        return end;
    case WC_TRY:
        return read_always(reader, at);
    case WC_TIMED:
        gk_open(reader->output, GK_TIMED);
        if (WC_TIMED_TYPE(code) == WC_TIMED_PIPE) {
            read_sublist_body(reader, at + 1);
            at = after(reader, at + 2, WC_SUBLIST_SKIP(word(reader, at + 1)));
        } else {
            gk_open(reader->output, GK_COMMAND);
            gk_close(reader->output);
            at++;
        }
        gk_close(reader->output);
        return at;
    case WC_FUNCDEF:
        return read_function(reader, at);
    case WC_FOR:
        return read_for(reader, at);
    case WC_SELECT:
        end = after(reader, at + 1, WC_SELECT_SKIP(code));
        at += 2;
        if (WC_SELECT_TYPE(code) == WC_SELECT_LIST)
            at = after(reader, at + 1, word(reader, at));
        gk_open(reader->output, GK_LOOP);
        read_list(reader, at);
        gk_close(reader->output);
        return end;
    case WC_WHILE:
        end = after(reader, at + 1, WC_WHILE_SKIP(code));
        gk_open(reader->output, GK_LOOP);
        read_list(reader, read_list(reader, at + 1));
        gk_close(reader->output);
        return end;
    case WC_REPEAT:
        end = after(reader, at + 1, WC_REPEAT_SKIP(code));
        gk_open(reader->output, GK_LOOP);
        read_list(reader, at + 2);
        gk_close(reader->output);
        return end;
    case WC_CASE:
        return read_case(reader, at);
    case WC_IF:
        end = after(reader, at + 1, WC_IF_SKIP(code));
        read_branches(reader, at + 1, end);
        return end;
    case WC_COND:
        gk_open(reader->output, GK_TEST);
        gk_close(reader->output);
        return read_condition(reader, at);
    case WC_ARITH:
        gk_open(reader->output, GK_ARITHMETIC);
        gk_close(reader->output);
        return at + 2;
    default:
        reader->bad = 1;
        return at;
    }
}

struct request {
    const char *text;
    struct gk_output *output;
    int status;
};

static void parse(void *pointer) {
    struct request *request = pointer;
    struct reader reader = {NULL, 0, request->output, 0};
    Eprog program;
    char *copy;

    initialize();
    stack_exhausted = 0;
    unsupported = 0;
    errflag = 0;
    lastval = 0;
    cmdsp = 0;
    nocorrect = 0;
    inwhat = IN_NOTHING;
    tokfd = 0;
    pushheap();
    copy = metafy(ztrdup(request->text), -1, META_REALLOC);
    program = parse_text(copy);
    if (stack_exhausted) {
        request->status = GK_LIMIT;
    } else if (program == NULL) {
        request->status = GK_SYNTAX;
    } else {
        reader.words = program->prog;
        reader.end = (size_t)((Wordcode)program->strs - program->prog);
        read_list(&reader, 0);
        request->status = stack_exhausted ? GK_LIMIT
                          : reader.bad    ? GK_RESOURCE
                                          : GK_OK;
    }
    if (request->output->failed || unsupported) request->status = GK_RESOURCE;
    errflag = 0;
    zsfree(copy);
    popheap();
}

int gk_zsh_parse(const char *text, struct gk_output *output) {
    struct request request = {text, output, GK_RESOURCE};

    if (!gk_run(parse, &request)) return GK_RESOURCE;
    return request.status;
}
