parser grammar PublicParser;
options { tokenVocab = PublicLexer; }
import BaseParser;

cmd  : baseCmd | next | rebalance ;
next : NEXT (a=number (fo=number (fs=forceSpend)?)? | fs=forceSpend)? ;
rebalance : REBALANCE (pct=number (fo=number)?)? ;
