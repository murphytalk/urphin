parser grammar PublicParser;
options { tokenVocab = PublicLexer; }
import BaseParser;

cmd  : baseCmd | next ;
next : NEXT (a=number (fo=number (fs=forceSpend)?)? | fs=forceSpend)? ;
