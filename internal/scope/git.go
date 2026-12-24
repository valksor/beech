package scope

import (
	"os"
	"path/filepath"
)

// GitData is the ".git" of the repository that holds dir, and for a linked worktree also the ".git" of the main
// checkout, which holds the entry of the worktree. root is the folder of the repository. It returns nothing without one.
func GitData(dir string) (root string, data []string) {
	for root = dir; ; root = filepath.Dir(root) {
		dotGit := filepath.Join(root, ".git")
		if info, err := os.Lstat(dotGit); err == nil {
			// A link could name any folder, and a checkout controls it.
			if info.IsDir() || info.Mode().IsRegular() {
				data = []string{dotGit}
			}
			if main, ok := mainCheckout(root); ok {
				data = append(data, filepath.Join(main, ".git"))
			}
			return root, data
		}
		if root == filepath.Dir(root) {
			return "", nil
		}
	}
}
