# Records in runs.txt the glyphs HarfBuzz sets texts with, for
# TestFeaturesAsHarfBuzz: lines "font, features, language, text, glyphs",
# the glyphs as "id@x,y" in font units (y up), then the advance.
#   python3 runs.py   (needs uharfbuzz)
import os
import uharfbuzz as hb

here = os.path.dirname(os.path.abspath(__file__))
MONO = ["a -> b => c != d", "== === !== <!-- -->", "x <= y >= z", "www ** //", "|> <| 0xFF", "a-->b <--> c", "#{a} ::= ...", "fi 10:30 (A)"]
TEXT = ["Hamburg 1234567890", "1/2 11/32 3/4", "1\u20442 11\u204432", "1st 2nd 3a", "ffi fi fl office", "10:30 (A) -- [B]", "AV To We. Yo, 7.4", "Text 0 H2O a-b", "st ct sp Quick"]
FEATURES = {
    "JetBrainsMono": (MONO, ["", "calt=0", "zero=1", "ss01=1", "ss02=1", "cv01=1,cv02=1", "frac=1", "calt=0,zero=1"]),
    "WorkSans": (TEXT, ["", "tnum=1", "onum=1", "frac=1", "ordn=1", "sups=1", "smcp=1", "smcp=1,c2sc=1", "dlig=1", "liga=0", "kern=0", "zero=1,tnum=1", "case=1", "ss02=1"]),
    "CrimsonPro": (TEXT, ["", "lnum=1", "onum=1,pnum=1", "tnum=1,lnum=1", "frac=1", "sups=1", "subs=1", "dlig=1", "liga=0,kern=0", "ordn=1"]),
}

with open(os.path.join(here, "runs.txt"), "w", encoding="utf-8") as out:
    for name, (texts, features) in FEATURES.items():
        face = hb.Face(hb.Blob.from_file_path(os.path.join(here, name + "-Subset.ttf")))
        font = hb.Font(face)
        for feats in features:
            for lang in ["en", "tr"] if feats == "" else ["en"]:
                for text in texts:
                    buf = hb.Buffer()
                    buf.add_str(text)
                    buf.direction, buf.script, buf.language = "ltr", "latn", lang
                    hb.shape(font, buf, {k: int(v) for k, v in (f.split("=") for f in feats.split(",") if f)})
                    pen, gs = 0, []
                    for i, p in zip(buf.glyph_infos, buf.glyph_positions):
                        gs.append(f"{i.codepoint}@{pen + p.x_offset},{p.y_offset}")
                        pen += p.x_advance
                    out.write("\t".join([name, feats, lang, text, " ".join(gs + [str(pen)])]) + "\n")
