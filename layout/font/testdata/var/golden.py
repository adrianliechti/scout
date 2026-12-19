"""Regenerates the variable font test data with fontTools (pip install fonttools).

    python3 golden.py subset 'Roboto[wdth,wght].ttf' 'Inter[opsz,wght].ttf'
    python3 golden.py

The first subsets the google/fonts originals (ofl/roboto, ofl/inter) to a
few glyphs. It adds two composite glyphs to Roboto, with transformed and
point-aligned components and variations of their own, and gives Inter an
HVAR table without an advance width map. The second writes golden.json:
what fontTools' instancer makes of the subsets at several coordinates
(glyph points, or component offsets, advances, bounds, metrics and GPOS
kerning), and the default kerning.
"""
import io
import json
import os
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.ttLib.tables._g_l_y_f import Glyph, GlyphComponent
from fontTools.ttLib.tables.TupleVariation import TupleVariation
from fontTools.varLib.hvar import add_HVAR
from fontTools.varLib.instancer import instantiateVariableFont

FONTS = {
    "Roboto-subset.ttf": ("AHVaenoézEZTÁ", [
        {}, {"wght": 100}, {"wght": 700}, {"wght": 900}, {"wght": 900, "wdth": 75},
        {"wght": 650, "wdth": 87.5}, {"wght": 553.7, "wdth": 93.25},
    ]),
    "Inter-subset.ttf": ("Hnoxé", [
        {}, {"wght": 900}, {"wght": 100, "opsz": 32}, {"opsz": 20}, {"wght": 650, "opsz": 28},
    ]),
}
HERE = os.path.dirname(os.path.abspath(__file__))


def make_subsets(sources):
    for (name, (text, _)), src in zip(FONTS.items(), sources):
        opts = subset.Options()
        opts.layout_features = ["kern"]
        opts.hinting = False
        font = TTFont(src)
        sub = subset.Subsetter(opts)
        sub.populate(text=text)
        sub.subset(font)
        if name.startswith("Roboto"):
            add_composites(font)
            add_HVAR(font)
        else:
            # index the advance deltas by glyph id: HVAR without a map
            add_HVAR(font)
            hvar = font["HVAR"].table
            store, mapping = hvar.VarStore, hvar.AdvWidthMap.mapping
            assert len(store.VarData) == 1
            vd = store.VarData[0]
            vd.Item = [vd.Item[mapping[g] & 0xFFFF] for g in font.getGlyphOrder()]
            vd.ItemCount = len(vd.Item)
            hvar.AdvWidthMap = None
        font.save(os.path.join(HERE, name))


def add_composites(font):
    """Adds Vturn (V rotated, and V scaled with a scaled offset, varying
    on their own) and Aanchor (A, and V aligned to it by points)."""
    glyf, gvar = font["glyf"], font["gvar"]

    def comp(base, flags=0, offset=None, points=None, transform=None):
        c = GlyphComponent()
        c.glyphName, c.flags = base, flags
        if points:
            c.firstPt, c.secondPt = points
        else:
            c.x, c.y = offset
        if transform:
            c.transform = transform
        return c

    for name, comps, adv, variations in [
        ("Vturn", [comp("V", offset=(100, 1300), transform=[[0, 1], [-1, 0]]),
                   comp("V", 0x800, offset=(700, 10), transform=[[0.5, 0], [0, 0.75]])], 1300, [
            TupleVariation({"wght": (0, 0.6, 1)}, [(37, -21), (11, 5), None, (55, 0), None, None]),
            TupleVariation({"wdth": (-1, -1, 0)}, [None, (-20, 3), None, (-40, 0), None, None]),
        ]),
        ("Aanchor", [comp("A", offset=(0, 0)), comp("V", points=(3, 0), transform=[[0.5, 0], [0, 0.5]])], 1336, []),
    ]:
        g = Glyph()
        g.numberOfContours, g.components = -1, comps
        glyf[name] = g
        font.setGlyphOrder(glyf.glyphOrder)
        g.recalcBounds(glyf)
        font["hmtx"][name] = (adv, g.xMin)
        if variations:
            gvar.variations[name] = variations


def kerning(font):
    """Returns the GPOS kerning of all glyph pairs (first subtable that applies)."""
    order = font.getGlyphOrder()
    gpos = font["GPOS"].table
    lookups = set()
    for rec in gpos.FeatureList.FeatureRecord:
        if rec.FeatureTag == "kern":
            lookups.update(rec.Feature.LookupListIndex)
    out = []
    for a in order:
        for b in order:
            v = 0
            for li in sorted(lookups):
                found = False
                for st in gpos.LookupList.Lookup[li].SubTable:
                    st = getattr(st, "ExtSubTable", st)
                    if st.LookupType != 2 or a not in st.Coverage.glyphs:
                        continue
                    if st.Format == 1:
                        ps = st.PairSet[st.Coverage.glyphs.index(a)]
                        for r in ps.PairValueRecord:
                            if r.SecondGlyph == b:
                                v, found = getattr(r.Value1, "XAdvance", 0) or 0, True
                    else:
                        c1 = st.ClassDef1.classDefs.get(a, 0)
                        c2 = st.ClassDef2.classDefs.get(b, 0)
                        rec = st.Class1Record[c1].Class2Record[c2]
                        v, found = getattr(rec.Value1, "XAdvance", 0) or 0, True
                    if found:
                        break
                if found:
                    break
            if v:
                out.append([order.index(a), order.index(b), v])
    return out


def instance(path, coords):
    vf = TTFont(path)
    loc = {a.axisTag: coords.get(a.axisTag, a.defaultValue) for a in vf["fvar"].axes}
    f = instantiateVariableFont(vf, loc, updateFontNames=False)
    buf = io.BytesIO()
    f.save(buf)
    buf.seek(0)
    f = TTFont(buf)
    glyphs = []
    for name in f.getGlyphOrder():
        g, (adv, lsb) = f["glyf"][name], f["hmtx"][name]
        if g.numberOfContours > 0:
            pts = [v for p in g.coordinates for v in p]
        elif g.numberOfContours < 0:
            # offsets, or the aligned points
            pts = [v for c in g.components for v in ((c.x, c.y) if hasattr(c, "x") else (c.firstPt, c.secondPt))]
        else:
            pts = []
        box = [g.xMin, g.yMin, g.xMax, g.yMax] if g.numberOfContours else [0, 0, 0, 0]
        glyphs.append({"name": name, "adv": adv, "lsb": lsb, "box": box, "pts": pts})
    hhea, os2, head = f["hhea"], f["OS/2"], f["head"]
    metrics = {
        "hhea": [hhea.ascent, hhea.descent, hhea.lineGap, hhea.advanceWidthMax],
        "typo": [os2.sTypoAscender, os2.sTypoDescender, os2.sTypoLineGap],
        "win": [os2.usWinAscent, os2.usWinDescent],
        "heights": [os2.sxHeight, os2.sCapHeight],
        "strikeout": [os2.yStrikeoutSize, os2.yStrikeoutPosition],
        "head": [head.xMin, head.yMin, head.xMax, head.yMax],
    }
    return {"coords": coords, "metrics": metrics, "kern": kerning(f), "glyphs": glyphs}


def golden():
    out = []
    for name, (_, coords) in FONTS.items():
        path = os.path.join(HERE, name)
        f = TTFont(path)
        axes = [[a.axisTag, a.minValue, a.defaultValue, a.maxValue] for a in f["fvar"].axes]
        out.append({"font": name, "axes": axes, "kern": kerning(f),
                    "instances": [instance(path, c) for c in coords]})
    with open(os.path.join(HERE, "golden.json"), "w") as fp:
        fp.write(dump(out) + "\n")


def dump(v, indent=""):
    """Formats v as JSON with one glyph per line."""
    if isinstance(v, list) and v and isinstance(v[0], dict):
        inner = indent + " "
        return "[\n" + ",\n".join(inner + dump(x, inner) for x in v) + "\n" + indent + "]"
    if isinstance(v, dict) and "name" not in v:
        inner = indent + " "
        items = [inner + json.dumps(k) + ": " + dump(x, inner) for k, x in v.items()]
        return "{\n" + ",\n".join(items) + "\n" + indent + "}" if items else "{}"
    return json.dumps(v, ensure_ascii=False, separators=(",", ":"))


if __name__ == "__main__":
    if sys.argv[1:2] == ["subset"]:
        make_subsets(sys.argv[2:])
    else:
        golden()
