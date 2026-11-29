package install

import "aacpanel/internal/hostpaths"

func pathsFor(env func(string) string, home string) hostpaths.Paths {
	return hostpaths.New(env).WithHome(home)
}
