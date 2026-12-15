package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/report"
	"github.com/itfightclub/rpmguard/internal/source"
)

// verifiedTypes are the files that are downloaded to compare their checksum,
// like the primary: the ones dnf 4 downloads by default (lrHandleInitBase in
// libdnf). Without one of them, or with a damaged one, dnf fails.
var verifiedTypes = []string{"group_gz", "modules", "prestodelta", "updateinfo"}

// verified reports whether files of this type in repomd are downloaded.
// "group" only counts if there is no "group_gz".
func verified(repomd repo.Repomd, typ string) bool {
	if typ == "group" {
		return !slices.ContainsFunc(repomd.Data, func(d repo.Data) bool { return d.Type == "group_gz" })
	}
	return slices.Contains(verifiedTypes, typ)
}

// usedByDnf reports whether dnf may download the files of this type: the
// primary, the verified ones, and their "_zck" versions, which replace the
// plain ones if dnf is built with zchunk.
func usedByDnf(repomd repo.Repomd, typ string) bool {
	plain := strings.TrimSuffix(typ, "_zck")
	return plain == "primary" || plain != "group" && verified(repomd, plain) || verified(repomd, typ)
}

var errOtherSize = errors.New("not the size in repomd.xml, so the checksum dnf compares can't be right either")

// checkFiles checks the files repomd.xml lists, except the primary, which is
// loaded separately: that they exist with the right size, and the checksum of
// the verified ones. -limit is only about packages. Without opt.strict, only
// the files dnf uses are checked, and sizes are not compared.
func checkFiles(ctx context.Context, opt options, src source.Source, repomd repo.Repomd, c check.Checker, rep *report.Report) error {
	var files []repo.Package
	primarySeen := false
	for _, d := range repomd.Data {
		if d.Type == "primary" && !primarySeen {
			primarySeen = true // the one Primary returned; a second one is checked
			continue
		}
		if !opt.strict && !usedByDnf(repomd, d.Type) {
			continue
		}
		f := repo.Package{
			Name: d.Type, Path: d.Location.Href, Base: d.Location.Base, Size: d.Size,
			Checksum: d.Checksum.Value, ChecksumType: d.Checksum.Type,
		}
		byChecksum := verified(repomd, d.Type) && d.Checksum.Given()
		if f.Size == 0 || !opt.strict && byChecksum {
			f.Size = -1 // repomd gives none, or dnf goes by the checksum alone
		}
		files = append(files, f)
	}
	produce := func(visit func(repo.Package) error) error {
		for _, f := range files {
			if err := visit(f); err != nil {
				return err
			}
		}
		return nil
	}
	fc := fileChecker{Checker: c, src: src, repomd: repomd}
	return runChecks(ctx, opt, "metadata files", len(files), produce, fc, func(r check.Result) {
		if !opt.strict {
			switch r.Status {
			case check.SizeMismatch:
				r.Status = check.OK
				if r.Package.Checksum != "" {
					// Either the size or the file is wrong. dnf only fails for
					// the second, and telling them apart needs a download.
					r.Status, r.Err = check.Error, errOtherSize
				}
			case check.SizeUnknown:
				r.Status = check.OK
			}
		}
		rep.AddFile(r)
	})
}

// fileChecker checks a metadata file like a package, and then, if it is a
// verified one that seems fine, downloads it to compare the checksum.
type fileChecker struct {
	check.Checker
	src    source.Source
	repomd repo.Repomd
}

func (c fileChecker) Check(ctx context.Context, f repo.Package) check.Result {
	r := c.Checker.Check(ctx, f)
	sum := repo.Checksum{Type: f.ChecksumType, Value: f.Checksum}
	if r.Status == check.Missing || r.Status == check.SizeMismatch || ctx.Err() != nil {
		return r
	}
	if clashes(c.repomd, f.Name, sum) {
		r.Status, r.Err = check.ChecksumMismatch, fmt.Errorf("two %s entries with different checksums: dnf compares one file with both", f.Name)
		return r
	}
	if r.Status == check.Error || !verified(c.repomd, f.Name) || !sum.Given() {
		return r
	}
	var mismatch *repo.ChecksumMismatchError
	n, err := c.download(ctx, f, sum)
	switch {
	case err != nil && ctx.Err() != nil:
		r.Status, r.Size, r.Err = check.Error, -1, ctx.Err() // not context.Cause: a signal's isn't Canceled
	case errors.Is(err, source.ErrNotFound):
		r.Status, r.Size = check.Missing, -1
	case errors.Is(err, repo.ErrTooLarge) && f.Size >= 0 && n > f.Size:
		r.Status, r.Size = check.SizeMismatch, -1 // there may be much more
	case err != nil && !errors.As(err, &mismatch):
		r.Status, r.Size, r.Err = check.Error, -1, err
	case f.Size >= 0 && n != f.Size:
		r.Status, r.Size = check.SizeMismatch, n
	case err != nil:
		r.Status, r.Size, r.Err = check.ChecksumMismatch, n, mismatch
	default:
		r.Status, r.Size = check.OK, n
	}
	return r
}

// clashes reports whether sum, of an entry of this type, differs from the
// first entry's. dnf keeps one path per type and compares that file with the
// checksum of every entry, so it refuses the repository. Checksums of
// different types can't be compared here and are let through.
func clashes(repomd repo.Repomd, typ string, sum repo.Checksum) bool {
	if typ != "primary" && !verified(repomd, typ) {
		return false
	}
	i := slices.IndexFunc(repomd.Data, func(d repo.Data) bool { return d.Type == typ })
	first := repomd.Data[i].Checksum
	return first.Given() && sum.Given() && strings.EqualFold(first.Type, sum.Type) && first.Value != sum.Value
}

// download reads f, up to one byte more than its listed size, and returns the
// bytes read, and an error if they don't match sum.
func (c fileChecker) download(ctx context.Context, f repo.Package, sum repo.Checksum) (int64, error) {
	src, err := elsewhere(c.src, f.Base)
	if err != nil {
		return 0, err
	}
	rc, err := src.Open(ctx, f.Path)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	limit := int64(maxMetadata)
	if f.Size >= 0 {
		limit = min(limit, f.Size)
	}
	n, err := sum.Verify(repo.WithContext(ctx, rc), limit)
	if err != nil {
		err = fmt.Errorf("%s: %w", f.Path, err)
	}
	return n, err
}

// elsewhere returns the source for a metadata file with this xml:base.
func elsewhere(src source.Source, base string) (source.Source, error) {
	if base == "" {
		return src, nil
	}
	h, ok := src.(*source.HTTPSource)
	if !ok {
		return nil, errors.New("metadata stored elsewhere (xml:base) can't be checked in a local repository")
	}
	u, err := source.ParseBase(base)
	if err != nil {
		return nil, err
	}
	other := *h
	other.Base = u
	return &other, nil
}
