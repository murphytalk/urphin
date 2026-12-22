parser grammar PublicParser;
options { tokenVocab = PublicLexer; }
import BaseParser;

cmd  : baseCmd ;
