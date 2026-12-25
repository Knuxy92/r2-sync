package tuishell

// Mock-only data for the TUI shell preview. Nothing here reads files,
// the network, or the sync engine; sizes/hashes are invented values.

type status int

const (
	statusLocalOnly status = iota
	statusDiffers
	statusRemoteOnly
	statusSynced
)

// Exported aliases so the real backend (cmd/storage-cf) can build
// EntryDTO values without naming the unexported status type.
const (
	StatusLocalOnly  status = statusLocalOnly
	StatusDiffers    status = statusDiffers
	StatusRemoteOnly status = statusRemoteOnly
	StatusSynced     status = statusSynced
)

func (s status) symbol() string {
	switch s {
	case statusLocalOnly:
		return "+"
	case statusDiffers:
		return "~"
	case statusRemoteOnly:
		return "-"
	default:
		return "="
	}
}

func (s status) label() string {
	switch s {
	case statusLocalOnly:
		return "local-only"
	case statusDiffers:
		return "differs"
	case statusRemoteOnly:
		return "remote-only"
	default:
		return "synced"
	}
}

type node struct {
	name          string
	isDir         bool
	status        status
	localSize     int64
	remoteSize    int64
	localHash     string
	remoteHash    string
	remoteMissing bool
	folded        bool
	parent        *node
	children      []*node
	path          string
	depth         int
}

func (n *node) effectiveSize() int64 {
	if n.localSize > 0 {
		return n.localSize
	}
	return n.remoteSize
}

func kb(v float64) int64 { return int64(v*1024 + 0.5) }

func localFile(name string, sizeKB float64, hash string) *node {
	return &node{name: name, status: statusLocalOnly, localSize: kb(sizeKB), localHash: hash}
}

func remoteFile(name string, sizeKB float64, hash string) *node {
	return &node{name: name, status: statusRemoteOnly, remoteSize: kb(sizeKB), remoteHash: hash}
}

func syncedFile(name string, sizeKB float64, hash string) *node {
	return &node{name: name, status: statusSynced, localSize: kb(sizeKB), remoteSize: kb(sizeKB), localHash: hash, remoteHash: hash}
}

func differsFile(name string, localKB, remoteKB float64, localHash, remoteHash string) *node {
	return &node{name: name, status: statusDiffers, localSize: kb(localKB), remoteSize: kb(remoteKB), localHash: localHash, remoteHash: remoteHash}
}

func dirNode(name string, children ...*node) *node {
	return &node{name: name, isDir: true, children: children}
}

func finalizeNodes(tops []*node) {
	var walk func(n, parent *node, depth int)
	walk = func(n, parent *node, depth int) {
		n.parent = parent
		n.depth = depth
		if parent == nil {
			n.path = n.name
		} else {
			n.path = parent.path + "/" + n.name
		}
		for _, c := range n.children {
			walk(c, n, depth+1)
		}
	}
	for _, t := range tops {
		walk(t, nil, 0)
	}
}

func buildSkillsMock() []*node {
	tops := []*node{
		dirNode("hallmark",
			syncedFile("SKILL.md", 8.2, "a1b2c3d"),
			dirNode("references",
				differsFile("design-tokens.md", 12.4, 11.9, "b2c3d4e", "b2c3d99"),
				localFile("typography.md", 6.1, "c3d4e5f"),
				syncedFile("color-palettes.md", 9.3, "d4e5f60"),
				remoteFile("layout-grids.md", 5.4, "e5f6071"),
			),
			dirNode("templates",
				localFile("landing.html", 24.8, "f607182"),
				differsFile("dashboard.html", 31.2, 29.0, "0718293", "07182aa"),
				syncedFile("pricing.html", 18.6, "18293a4"),
			),
		),
		dirNode("handoff",
			localFile("SKILL.md", 4.7, "293a4b5"),
			syncedFile("agent-brief.md", 7.9, "3a4b5c6"),
			differsFile("checklist.md", 3.2, 3.0, "4b5c6d7", "4b5c6dd"),
			dirNode("templates",
				localFile("handoff-note.md", 2.4, "5c6d7e8"),
				remoteFile("kickoff.html", 11.1, "6d7e8f9"),
			),
		),
		dirNode("how-plan",
			differsFile("SKILL.md", 9.8, 9.1, "7e8f90a", "7e8f9bb"),
			localFile("workflow.md", 5.5, "8f90a1b"),
			syncedFile("estimation.md", 4.2, "90a1b2c"),
			dirNode("diagrams",
				localFile("flow.html", 27.3, "a1b2c3e"),
				differsFile("timeline.html", 19.4, 18.2, "b2c3d4f", "b2c3d40"),
				remoteFile("gantt.html", 15.7, "c3d4e51"),
			),
		),
		dirNode("hyperframes-animation",
			syncedFile("SKILL.md", 14.6, "d4e5f62"),
			localFile("README.md", 3.8, "e5f6073"),
			dirNode("adapters",
				localFile("gsap.md", 8.9, "f607184"),
				differsFile("lottie.md", 6.3, 5.9, "0718295", "071829c"),
				syncedFile("three-js.md", 10.2, "18293a6"),
				localFile("anime.md", 7.4, "293a4b7"),
				remoteFile("waapi.md", 5.1, "3a4b5c8"),
				differsFile("css-keyframes.md", 4.9, 4.4, "4b5c6d9", "4b5c601"),
			),
			dirNode("blueprints",
				localFile("kinetic-type.md", 12.7, "5c6d7ea"),
				remoteFile("animated-map.md", 9.6, "6d7e8fb"),
				differsFile("chart-hit.md", 13.5, 12.1, "7e8f90c", "7e8f933"),
				syncedFile("logo-sting.md", 6.8, "8f90a1d"),
				localFile("stat-countup.md", 5.9, "90a1b2e"),
				differsFile("lower-third.md", 3.7, 3.3, "a1b2c3f", "a1b2c44"),
			),
			dirNode("examples",
				syncedFile("hero.html", 42.1, "b2c3d50"),
				localFile("kinetic.html", 38.4, "c3d4e61"),
				remoteFile("lottie-demo.html", 33.9, "d4e5f72"),
				differsFile("chart.html", 47.2, 44.0, "e5f6074", "e5f6099"),
				localFile("map.html", 29.8, "f607185"),
				syncedFile("poster.html", 25.5, "0718296"),
			),
		),
		dirNode("caveman",
			localFile("SKILL.md", 2.9, "18293a7"),
			syncedFile("README.md", 1.8, "293a4b8"),
			dirNode("modes",
				localFile("lite.md", 1.2, "3a4b5c9"),
				remoteFile("ultra.md", 1.5, "4b5c6da"),
				differsFile("wenyan.md", 2.1, 1.9, "5c6d7eb", "5c6d711"),
			),
		),
		dirNode("plan-review",
			differsFile("SKILL.md", 7.2, 6.8, "6d7e8fc", "6d7e822"),
			localFile("checklist.md", 3.4, "7e8f90d"),
			dirNode("examples",
				syncedFile("review.html", 16.3, "8f90a1e"),
				remoteFile("notes.md", 4.4, "90a1b2f"),
				localFile("rubric.md", 5.0, "a1b2c40"),
			),
		),
	}
	finalizeNodes(tops)
	return tops
}

func buildConfigMock() []*node {
	tops := []*node{
		differsFile("AGENTS.md", 19.4, 18.7, "b2c3d51", "b2c3d88"),
		localFile("opencode.jsonc", 5.4, "c3d4e62"),
	}
	finalizeNodes(tops)
	return tops
}

func buildProjectsMock() []*node {
	tops := []*node{
		dirNode("website",
			syncedFile("index.html", 6.8, "a2b3c4d"),
			localFile("styles.css", 3.1, "b3c4d5e"),
		),
		dirNode("resume",
			differsFile("resume.pdf", 9.4, 8.9, "c4d5e6f", "c4d5e60"),
			remoteFile("cover-letter.md", 2.2, "d5e6f71"),
		),
		localFile("notes.md", 1.4, "e6f7082"),
	}
	finalizeNodes(tops)
	return tops
}
