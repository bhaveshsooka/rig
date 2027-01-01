package main

import (
	"errors"
	"io/fs"
	"os"
	"sort"
)

// Local files are the untracked ones listed under [local]: secrets and other
// things that must never be committed. Each lives somewhere you back up, such
// as a secrets folder, and rig links it into place. rig never moves, copies
// or overwrites them, so they are never backed up into rig's state folder.

// localAction is one local file and what apply would do with it.
type localAction struct {
	Rel    string // path relative to home
	Source string // where the file really lives; empty means "just check it exists"
	Kind   string // kindOK, kindLink, kindRelink or kindMissing
	Detail string
}

// kindMissing means a local file can't be put in place; the detail says why.
const kindMissing = "missing"

func (f *Fleet) planLocal() ([]localAction, error) {
	rels := make([]string, 0, len(f.Config.Local))
	for rel := range f.Config.Local {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	var out []localAction
	for _, rel := range rels {
		a := localAction{Rel: rel}
		if src := f.Config.Local[rel]; src != "" {
			a.Source = f.expand(src)
		}
		dst := f.dst(rel)
		_, dstErr := os.Lstat(dst)
		dstMissing := errors.Is(dstErr, fs.ErrNotExist)
		if dstErr != nil && !dstMissing {
			return nil, dstErr
		}
		_, srcErr := os.Stat(a.Source)
		srcMissing := a.Source == "" || errors.Is(srcErr, fs.ErrNotExist)
		// A link whose target is gone (the source moved) holds nothing: replace it.
		_, targetErr := os.Stat(dst)
		dstBroken := !dstMissing && errors.Is(targetErr, fs.ErrNotExist)

		switch {
		case a.Source == "" && dstMissing:
			a.Kind, a.Detail = kindMissing, "create it yourself"
		case a.Source == "":
			a.Kind = kindOK
		case f.pointsTo(dst, a.Source) || (useCopies && !dstMissing && !srcMissing):
			a.Kind = kindOK
		case (dstMissing || dstBroken) && srcMissing:
			a.Kind, a.Detail = kindMissing, "put it at "+a.Source
		case dstMissing:
			a.Kind = kindLink
		case dstBroken:
			a.Kind = kindRelink
		case srcMissing:
			a.Kind, a.Detail = kindMissing, "exists here only; move it to "+a.Source+" so it's backed up"
		default:
			same, err := sameContent(a.Source, dst)
			if err != nil {
				return nil, err
			}
			if same {
				a.Kind = kindRelink
			} else {
				a.Kind, a.Detail = kindMissing, "differs from "+a.Source+"; keep one and delete the other"
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func (f *Fleet) applyLocal(a localAction) error {
	dst := f.dst(a.Rel)
	switch a.Kind {
	case kindLink:
		return place(a.Source, dst)
	case kindRelink:
		// Same content as the source, so nothing is lost by removing it.
		return replace(a.Source, dst)
	}
	return nil
}

// localMissing counts local files that need you to do something.
func localMissing(actions []localAction) int {
	n := 0
	for _, a := range actions {
		if a.Kind == kindMissing {
			n++
		}
	}
	return n
}
