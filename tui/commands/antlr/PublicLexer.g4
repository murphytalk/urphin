lexer grammar PublicLexer;
options { caseInsensitive = true; }
import BaseLexer;

NEXT : 'NEXT' -> pushMode(ARGS);
