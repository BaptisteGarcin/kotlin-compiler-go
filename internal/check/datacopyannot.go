package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// copyVisibilityAnnotations checks where @ConsistentCopyVisibility and
// @ExposedCopyVisibility are written, as kotlinc's
// FirDataClassConsistentDataCopyAnnotationChecker: only on a data class
// (DATA_CLASS_CONSISTENT_COPY_WRONG_ANNOTATION_TARGET, of the first of
// them), and not both
// (DATA_CLASS_CONSISTENT_COPY_AND_EXPOSED_COPY_ARE_INCOMPATIBLE_ANNOTATIONS,
// of each), and not where the primary constructor is public
// (REDUNDANT_ANNOTATION).
func (c *Checker) copyVisibilityAnnotations(d *syntax.ClassDecl) {
	consistent, exposed := d.Find("", "ConsistentCopyVisibility"), d.Find("", "ExposedCopyVisibility")
	if consistent == nil && exposed == nil {
		return
	}
	if !d.Data || d.Interface || d.Object || d.Anonymous {
		a := consistent
		if a == nil {
			a = exposed
		}
		c.errorf(a.P, "DATA_CLASS_CONSISTENT_COPY_WRONG_ANNOTATION_TARGET", "'@ConsistentCopyVisibility' and '@ExposedCopyVisibility' can only be applied to data classes.")
		return
	}
	if consistent != nil && exposed != nil {
		for _, a := range []*syntax.Annotation{exposed, consistent} {
			c.errorf(a.P, "DATA_CLASS_CONSISTENT_COPY_AND_EXPOSED_COPY_ARE_INCOMPATIBLE_ANNOTATIONS", "'@ConsistentCopyVisibility' and '@ExposedCopyVisibility' are incompatible.")
		}
	}
	// Either says nothing of a public primary constructor's copy(),
	// whose visibility is the same either way: REDUNDANT_ANNOTATION.
	// With DataClassCopyRespectsConstructorVisibility so does
	// @ConsistentCopyVisibility of any.
	public := d.HasPrimary && d.CtorMods.Visibility == syntax.Public
	if consistent != nil && (public || c.u.features.On(langfeat.DataClassCopyRespectsConstructorVisibility)) {
		c.warnf(consistent.P, "REDUNDANT_ANNOTATION", "Annotation 'kotlin.ConsistentCopyVisibility' is redundant.")
	}
	if exposed != nil && public {
		c.warnf(exposed.P, "REDUNDANT_ANNOTATION", "Annotation 'kotlin.ExposedCopyVisibility' is redundant.")
	}
}
