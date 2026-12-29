package resolver

import (
	"fmt"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/internal/styles"
	"maps"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/tree"
)

type Resolver struct {
	// DependencyGraph maps ParentTable -> []ChildTables
	dependencyGraph map[string][]string
	// Dependencies maps TableName -> Set of AllPrerequisiteTables
	Dependencies map[string]map[string]struct{}

	// treeCache holds the fully-built tree for every table whose Dependencies
	// set is already complete, keyed by table name. Without this, a
	// diamond-shaped schema (two tables sharing a common ancestor) re-walks
	// the shared ancestor's whole subtree once per incoming path — classic
	// overlapping-subproblems blowup. Safe to reuse across calls: a table's
	// FK columns always point at the same parents regardless of who's
	// asking, so "does X's own subtree loop back into X" is a fixed property
	// of the schema, already correctly determined the first time X was
	// fully resolved (see docs/time-complexity-audit.md).
	treeCache map[string]*tree.Tree
}

func New() *Resolver {
	return &Resolver{
		dependencyGraph: make(map[string][]string),
		Dependencies:    make(map[string]map[string]struct{}),
		treeCache:       make(map[string]*tree.Tree),
	}
}

// GetDependenciesForTables returns a map containing all unique dependencies for the given list of tables.
// Make sure to call GetDependencyTreeUI before calling this
func (r *Resolver) GetDependenciesForTables(tables []string) map[string]struct{} {
	result := make(map[string]struct{})

	for _, table := range tables {
		if deps, exists := r.Dependencies[table]; exists {
			for dep := range deps {
				result[dep] = struct{}{}
			}
		}
	}

	return result
}

// parentRef describes a direct FK edge from a table to one of its parents.
type parentRef struct {
	table       string
	cardinality string // "1:1" when the FK column is unique, "M:1" otherwise
}

// GetDependencyTree builds and returns a lipgloss/tree Tree while populating r.Dependencies.
func (r *Resolver) GetDependencyTreeUI(tableName string, tables map[string]*models.Entity, visited map[string]bool) *tree.Tree {
	if visited == nil {
		visited = make(map[string]bool)
	}

	// Ensure map entry exists for this table
	if _, exists := r.Dependencies[tableName]; !exists {
		r.Dependencies[tableName] = make(map[string]struct{})
	}

	t := tree.New().Root(styles.Node.Render(tableName))

	// A cycle within the CURRENT traversal path takes priority over the
	// memoized-result cache below — re-entering a table already on this
	// path is a real cycle regardless of whether that table was previously
	// fully resolved via some other, unrelated path.
	if visited[tableName] {
		return t.Child(lipgloss.NewStyle().Faint(true).Render("(circular reference)"))
	}

	// Already fully resolved from a previous call. Dependencies[tableName] is
	// already complete, so return a lightweight placeholder here and leave the
	// full cached subtree unattached — attaching the real subtree as a child
	// would make lipgloss/tree re-render it in full every time it's
	// referenced (it walks a DAG as if every edge were a fresh tree),
	// reintroducing the same blowup as a rendering cost even though the
	// Dependencies computation above is already fixed.
	if _, ok := r.treeCache[tableName]; ok {
		return tree.New().Root(styles.Node.Render(tableName) + lipgloss.NewStyle().Faint(true).Render(" (see above)"))
	}

	visited[tableName] = true

	entity, exists := tables[tableName]
	if !exists {
		r.treeCache[tableName] = t
		return t
	}

	// Collect unique direct parent tables
	seenParents := make(map[string]bool)
	var parents []parentRef

	for _, col := range entity.Columns {
		parent, isFK := col.FK()
		if isFK && parent != tableName && !seenParents[parent] {
			seenParents[parent] = true
			cardinality := "M:1"
			if col.HasUniqueConstraint() {
				cardinality = "1:1"
			}
			parents = append(parents, parentRef{table: parent, cardinality: cardinality})
			// Record direct dependency
			r.Dependencies[tableName][parent] = struct{}{}
		}
	}

	// Recurse over parents, attach child trees, and draw each branch with its cardinality
	// baked into the connector itself, e.g. "├─(1:1)─▶ parent_table".
	for _, parent := range parents {
		// Copy visited map per branch to allow shared dependencies across distinct subtrees
		branchVisited := make(map[string]bool, len(visited))
		maps.Copy(branchVisited, visited)

		childTree := r.GetDependencyTreeUI(parent.table, tables, branchVisited)
		t.Child(childTree)

		// Merge parent's transitive dependencies into current table
		if parentDeps, ok := r.Dependencies[parent.table]; ok {
			for dep := range parentDeps {
				r.Dependencies[tableName][dep] = struct{}{}
			}
		}
	}

	t.Enumerator(cardinalityEnumerator(parents))
	t.Indenter(cardinalityIndenter(parents))

	r.treeCache[tableName] = t

	return t
}

// cardinalityEnumerator draws each branch as "├─(cardinality)─▶" / "╰─(cardinality)─▶",
// baking the relationship type directly into the connector.
func cardinalityEnumerator(parents []parentRef) tree.Enumerator {
	return func(children tree.Children, i int) string {
		corner := "├─"
		if children.Length()-1 == i {
			corner = "╰─"
		}
		return fmt.Sprintf("%s(%s)─▶", corner, parents[i].cardinality)
	}
}

// cardinalityIndenter continues the vertical bar under a branch at the same width
// as cardinalityEnumerator produces, so nested subtrees line up under the first
// letter of the table name. Width is measured in display columns via lipgloss.Width,
// since the connector is built from multi-byte box-drawing runes.
func cardinalityIndenter(parents []parentRef) tree.Indenter {
	enum := cardinalityEnumerator(parents)
	return func(children tree.Children, i int) string {
		width := lipgloss.Width(enum(children, i))
		if children.Length()-1 == i {
			return strings.Repeat(" ", width)
		}
		return "│" + strings.Repeat(" ", width-1)
	}
}

// GetRequiredTables returns a deduplicated list of all target tables and their recursive prerequisites.
func (r *Resolver) GetRequiredTables(lookups []string, allTables map[string]*models.Entity) []string {
	lookupSet := make(map[string]struct{})

	if len(lookups) > 0 {
		// Pull all recursive ancestors
		deps := r.GetDependenciesForTables(lookups)
		for dep := range deps {
			lookupSet[dep] = struct{}{}
		}
		// Include the requested target tables themselves
		for _, l := range lookups {
			lookupSet[l] = struct{}{}
		}
	} else {
		// If no specific lookups provided, target every table in the schema
		for t := range allTables {
			lookupSet[t] = struct{}{}
		}
	}

	required := make([]string, 0, len(lookupSet))
	for table := range lookupSet {
		required = append(required, table)
	}

	return required
}
