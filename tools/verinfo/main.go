package main

import (
	"fmt"
	"os"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: verinfo <app.ico> <out_windows_amd64.syso>")
		os.Exit(2)
	}
	ico, err := os.Open(os.Args[1])
	must(err)
	icon, err := winres.LoadICO(ico)
	ico.Close()
	must(err)

	rs := winres.ResourceSet{}
	must(rs.SetIcon(winres.ID(1), icon))

	vi := version.Info{}
	vi.SetFileVersion("0.1.10.0")
	vi.SetProductVersion("0.1.10.0")
	vi.Type = version.App
	for _, lang := range []uint16{0x0409, 0x0804} {
		for _, kv := range [][2]string{
			{version.FileDescription, "光埠快传・Lumferry"},
			{version.ProductName, "光埠快传"},
			{version.InternalName, "Lumferry"},
			{version.OriginalFilename, "Lumferry.exe"},
			{version.CompanyName, "Lumferry"},
			{version.LegalCopyright, "Lumferry contributors · GPL-3.0-only"},
		} {
			must(vi.Set(lang, kv[0], kv[1]))
		}
	}
	rs.SetVersionInfo(vi)

	out, err := os.Create(os.Args[2])
	must(err)
	must(rs.WriteObject(out, winres.ArchAMD64))
	must(out.Close())
	fmt.Println("wrote", os.Args[2])
}
