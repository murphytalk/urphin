lexer grammar BaseLexer;

// ──────────────────────────── default mode: command names ────────────────────────────
WS: [ \t\r\n]+ -> skip;

DTX      : 'DTX'       -> pushMode(ARGS);
FXTX     : 'FXTX'      -> pushMode(ARGS);
G        : 'G'         -> pushMode(ARGS);
HELP     : 'HELP'      -> pushMode(ARGS);
MTX      : 'MTX'       -> pushMode(ARGS);
POS      : 'POS'       -> pushMode(ARGS);
SPLIT    : 'SPLIT'     -> pushMode(ARGS);
TRANS    : 'TRANS'     -> pushMode(TRADE_ARGS);
TX       : 'TX'        -> pushMode(ARGS);
ATX      : 'ATX'       -> pushMode(TRADE_ARGS);
WATCH    : 'WATCH'     -> pushMode(ARGS);
PROP     : 'PROP'      -> pushMode(PROP_MODE);

UNKNOWN_WORD : [A-Z0-9_-]+ ;
UNKNOWN_CHAR : . ;

fragment CCY_FRAG     : 'USD' | 'JPY' | 'CNY' | 'HKD' ;
fragment WORD
  : [A-Z] [A-Z] [A-Z]? [A-Z]? [A-Z]? [A-Z]? [A-Z]? [A-Z]? [A-Z]? [A-Z]?
  ;
fragment PORTFOLIO_FRAG : WORD ;
fragment TICKER_FRAG
  : [A-Z0-9][A-Z0-9][A-Z0-9] '.SI'
  | [0-9][0-9][0-9][0-9] '.HK'
  | [0-9][0-9][0-9][0-9][0-9][0-9] '.SZ'
  | [0-9][0-9][0-9][0-9][0-9][0-9] '.SS'
  | [0-9][0-9][0-9][0-9A-Z] '.T'
  | [A-Z][A-Z][A-Z] '.' [A-Z][A-Z][A-Z]
  | PORTFOLIO_FRAG
  | '/'? [A-Z] [A-Z]? [A-Z]? [A-Z]? [A-Z]? ('.' [A-Z] [A-Z]?)? ;

// ──────────────────────────── ARGS mode ────────────────────────────
mode ARGS;

DATE : [0-9][0-9][0-9][0-9] [01][0-9] [0-3][0-9] ;
CCY      : CCY_FRAG ;
CCY_PAIR : CCY_FRAG '.' CCY_FRAG ;
SIDE      : 'BUY' | 'SELL' | 'SPLIT' ;
FILTER    : 'ALL' | 'CLOSE' | 'OPEN' ;
TRUE_KW   : 'TRUE' ;
BOOL_KW   : 'FALSE' | 'YES' | 'NO' ;
BROKER1  : 'B1' ;
BROKER2  : 'B2' ;
BROKER3  : 'B3' ;
BROKER4  : 'B4' ;
BROKER5  : 'B5' ;
BROKER6  : 'B6' ;
BROKER7  : 'B7' ;
BROKER8  : 'B8' ;
BROKER9  : 'B9' ;

PORTFOLIO : PORTFOLIO_FRAG ;
TICKER : TICKER_FRAG ;
TICKERS_LIST : [A-Z,]+ ;
INT   : [0-9]+ ;
FLOAT : '-'? [0-9]* '.' [0-9]+ ;
ARGS_WS  : [ \t\r\n]+ -> skip ;
ARGS_ANY : . ;

mode TRADE_ARGS;
TRADE_DATE : [0-9][0-9][0-9][0-9] [01][0-9] [0-3][0-9] -> type(DATE) ;
TRADE_CCY_PAIR : CCY_FRAG '.' CCY_FRAG -> type(CCY_PAIR) ;
TRADE_CCY : CCY_FRAG -> type(CCY) ;
TRADE_SIDE : ('BUY' | 'SELL' | 'SPLIT') -> type(SIDE) ;
TRADE_FILTER : ('ALL' | 'CLOSE' | 'OPEN') -> type(FILTER) ;
TRADE_TRUE : 'TRUE' -> type(TRUE_KW) ;
TRADE_BOOL : ('FALSE' | 'YES' | 'NO') -> type(BOOL_KW) ;
B_BROKER1 : 'B1' -> type(BROKER1);
B_BROKER2 : 'B2' -> type(BROKER2);
B_BROKER3 : 'B3' -> type(BROKER3);
B_BROKER4 : 'B4' -> type(BROKER4);
B_BROKER5 : 'B5' -> type(BROKER5);
B_BROKER6 : 'B6' -> type(BROKER6);
B_BROKER7 : 'B7' -> type(BROKER7);
B_BROKER8 : 'B8' -> type(BROKER8);
B_BROKER8 : 'B9' -> type(BROKER9);
TRADE_PORTFOLIO : PORTFOLIO_FRAG -> type(PORTFOLIO) ;
TRADE_TICKER : TICKER_FRAG -> type(TICKER) ;
TRADE_TICKERS_LIST : [A-Z,]+ -> type(TICKERS_LIST) ;
TRADE_NUMBER: '-'? ([0-9]+ ('.' [0-9]*)? | '.' [0-9]+) ('e' [+-]? [0-9]+)? ;
INT_TRADE : [0-9]+ -> type(INT) ;
FLOAT_TRADE : '-'? [0-9]* '.' [0-9]+ -> type(FLOAT) ;
TRADE_WS : [ \t\r\n]+ -> skip ;
TRADE_ANY : . ;

// PROP mode
mode PROP_MODE;
PROP_TX        : 'TX' ;
PROP_TICKER_KW : 'TICKER' ;
PROP_NONE      : 'NONE' ;
P_BROKER1  : 'B1' -> type(BROKER1);
P_BROKER2  : 'B2' -> type(BROKER2);
P_BROKER3  : 'B3' -> type(BROKER3);
P_BROKER4  : 'B4' -> type(BROKER4);
P_BROKER5  : 'B5' -> type(BROKER5);
P_BROKER6  : 'B6' -> type(BROKER6);
P_BROKER7  : 'B7' -> type(BROKER7);
P_BROKER8  : 'B8' -> type(BROKER8);
P_BROKER8  : 'B9' -> type(BROKER9);
P_TICKER      : TICKER_FRAG -> type(TICKER);
P_INT         : [0-9]+ -> type(INT);
PROP_PATH  : [A-Z0-9_/]+ ;
PROP_VALUE : ~[ \t\r\n]+ ;
PROP_WS  : [ \t\r\n]+ -> skip ;
PROP_ANY : . ;
