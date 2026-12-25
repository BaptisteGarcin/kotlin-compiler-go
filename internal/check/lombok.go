package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// lombokOnKotlin are the annotations that kotlinc's lombok plugin acts
// on where they are written on Kotlin declarations: it generates members
// that kc doesn't, so that they are reported rather than ignored.
var lombokOnKotlin = map[string]bool{
	"lombok/extern/java/Log":                 true,
	"lombok/extern/slf4j/Slf4j":              true,
	"lombok/extern/slf4j/XSlf4j":             true,
	"lombok/extern/log4j/Log4j":              true,
	"lombok/extern/log4j/Log4j2":             true,
	"lombok/extern/apachecommons/CommonsLog": true,
	"lombok/extern/flogger/Flogger":          true,
	"lombok/extern/jbosslog/JBossLog":        true,
	"lombok/ToString":                        true,
	"lombok/ToString$Include":                true,
	"lombok/ToString$Exclude":                true,
	"lombok/EqualsAndHashCode":               true,
	"lombok/EqualsAndHashCode$Include":       true,
	"lombok/EqualsAndHashCode$Exclude":       true,
	"lombok/NoArgsConstructor":               true,
	"lombok/Builder":                         true,
	"lombok/Builder$Default":                 true,
	"lombok/Singular":                        true,
}

// lombokAnnotation reports annotation a, of class cls, if it is one of
// Lombok's and the lombok plugin applies: as unsupported by kc if
// kotlinc's plugin generates code for it, else with that plugin's
// warning that it isn't supported in Kotlin.
func (c *Checker) lombokAnnotation(a *syntax.Annotation, cls *types.ClassSym) {
	if !c.u.lombok || !strings.HasPrefix(cls.Name, "lombok/") {
		return
	}
	name := cls.Name[strings.LastIndexAny(cls.Name, "/$")+1:]
	if lombokOnKotlin[cls.Name] {
		c.unsupported(a.P, "lombok", "Lombok's annotation '%s' on a Kotlin declaration is not supported: only the members Lombok gives Java classes are", name)
		return
	}
	c.warnf(a.P, "ANNOTATION_IS_NOT_SUPPORTED", "Lombok annotation '%s' is not supported in Kotlin.", name)
}
