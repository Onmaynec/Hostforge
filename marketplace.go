package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

type marketHit struct {
	ProjectID string `json:"project_id"`
	Slug string `json:"slug"`
	Title string `json:"title"`
	Description string `json:"description"`
	ServerSide string `json:"server_side"`
	ProjectType string `json:"project_type"`
}

func marketQuery(profile,version,query string)(string,error){
	if !providerVersion.MatchString(version) || version=="latest" || len(query)>100 || (profile!="paper"&&profile!="fabric") { return "",errMarketInput }
	projectTypes:=[]string{"project_type:mod"}
	if profile=="paper" { projectTypes=append(projectTypes,"project_type:plugin") }
	facets,_:=json.Marshal([][]string{projectTypes,{"categories:"+profile},{"versions:"+version},{"server_side:required","server_side:optional"}})
	q:=url.Values{"query":{strings.TrimSpace(query)},"facets":{string(facets)},"limit":{"20"}}
	return "https://api.modrinth.com/v2/search?"+q.Encode(),nil
}

type marketInputError struct{}
func (marketInputError) Error()string{return "Укажите Paper/Fabric, точную версию Minecraft и запрос до 100 символов"}
var errMarketInput error=marketInputError{}

func (a *App) marketplaceAPI(w http.ResponseWriter,r *http.Request){
	if r.Method!=http.MethodGet { http.Error(w,"Метод запроса не поддерживается",405);return }
	q:=r.URL.Query()
	location,err:=marketQuery(q.Get("profile"),q.Get("version"),q.Get("q"))
	if err!=nil { http.Error(w,err.Error(),400);return }
	var data struct{ Hits []marketHit `json:"hits"` }
	if err:=providerJSON(r.Context(),providerClient,location,&data);err!=nil { http.Error(w,"Не удалось получить каталог Modrinth: "+err.Error(),502);return }
	out:=[]marketHit{}
	for _,h:=range data.Hits {
		if len(out)>=20 { break }
		if !providerVersion.MatchString(h.Slug)||len(h.Title)>256||len(h.Description)>2048 { continue }
		out=append(out,h)
	}
	reply(w,map[string]any{"hits":out})
}
