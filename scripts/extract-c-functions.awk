# Print named C functions from a Zsh source file without any change.
#
# Usage: awk -v names="gethere untokenize" -f extract-c-functions.awk exec.c
#
# In Zsh sources, a "/**/" line comes before each function, the function name
# starts a line, and a closing brace alone on a line ends the function.
# The program fails when it does not find every function.

BEGIN {
    name_count = split(names, list, " ")
    for (i = 1; i <= name_count; i++) wanted[list[i]] = 1
}

/^\/\*\*\/$/ && !printing { header = ""; collecting = 1; next }

collecting {
    header = header $0 "\n"
    if (match($0, /^[A-Za-z_0-9]+\(/)) {
        collecting = 0
        if (substr($0, 1, RLENGTH - 1) in wanted) {
            printf "\n/* From %s. */\n\n%s", FILENAME, header
            printing = 1
            found++
        }
        next
    }
    if ($0 ~ /[;}]$/) collecting = 0
    next
}

printing {
    print
    if ($0 == "}") printing = 0
}

END {
    if (found != name_count) {
        print "extract-c-functions: found " found + 0 " of " name_count \
            " functions in " FILENAME > "/dev/stderr"
        exit 1
    }
}
