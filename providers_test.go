package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestPaperStableArtifact(t *testing.T){
	var builds []paperBuild
	sum:=strings.Repeat("a",64)
	body:=`[{"id":9,"channel":"EXPERIMENTAL","downloads":{"server:default":{"url":"https://fill-data.papermc.io/a","size":12,"checksums":{"sha256":"`+sum+`"}}}},{"id":8,"channel":"STABLE","downloads":{"server:default":{"url":"https://evil.invalid/a","size":12,"checksums":{"sha256":"`+sum+`"}}}},{"id":7,"channel":"STABLE","downloads":{"server:default":{"url":"https://fill-data.papermc.io/a","size":12,"checksums":{"sha256":"`+sum+`"}}}}]`
	if err:=json.Unmarshal([]byte(body),&builds);err!=nil {t.Fatal(err)}
	got,err:=paperArtifact(builds)
	if err!=nil||got.Build!="7"||got.SHA256!=sum {t.Fatal(got,err)}
	if _,err:=paperArtifact(builds[:2]);err==nil {t.Fatal("accepted invalid build")}
}

func TestProviderURLAndMarket(t *testing.T){
	for _,raw:=range []string{"http://fill.papermc.io","https://fill.papermc.io.evil.invalid","https://user@meta.fabricmc.net","https://api.modrinth.com:443"}{
		u,_:=url.Parse(raw);if providerURL(u){t.Fatal(raw)}
	}
	location,err:=marketQuery("fabric","1.21.1","test & query")
	if err!=nil {t.Fatal(err)}
	u,err:=url.Parse(location)
	if err!=nil||u.Query().Get("query")!="test & query"||!strings.Contains(u.Query().Get("facets"),"categories:fabric"){t.Fatal(location,err)}
	if _,err:=marketQuery("fabric","../bad","");err==nil {t.Fatal("unsafe version")}
	if resumableInstall(InstallRequest{Game:"minecraft",Profile:"paper"}) {t.Fatal("unsafe resume")}
}
