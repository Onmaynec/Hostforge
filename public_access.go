package main

import (
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "log"
    "net"
    "net/http"
    "os"
    "strconv"
    "strings"
    "time"
)

type PublicSettings struct {
    GatewayPort int `json:"gateway_port"`
    Address string `json:"address"`
}

type PublicState struct {
    Available bool `json:"available"`
    Configured bool `json:"configured"`
    Enabled bool `json:"enabled"`
    Reserved bool `json:"reserved"`
    Ready bool `json:"ready"`
    Connections int `json:"connections"`
    Reason string `json:"reason"`
    Origin string `json:"origin,omitempty"`
}

func validatePublicSettings(s Server) error {
    if s.Public==nil { return nil }
    p:=s.Public
    if s.Game!="minecraft" || s.Port<1 || s.Port==8788 || p.GatewayPort<1024 || p.GatewayPort>65535 || p.GatewayPort==8788 || p.GatewayPort==s.Port {
        return errors.New("Публичный шлюз требует отдельного TCP-порта 1024–65535 и игрового порта Minecraft, отличного от 8788")
    }
    if p.Address!="" {
        if _,err:=parseJoinAddress(p.Address);err!=nil { return err }
    }
    return nil
}

func publicPortConflict(records []Server,s Server) error {
    for _,other:=range records {
        if s.ID!="" && other.ID==s.ID { continue }
        if other.Public!=nil && s.Port==other.Public.GatewayPort {
            return errors.New("Игровой порт зарезервирован шлюзом другого сервера")
        }
        if s.Public!=nil && (other.Port==s.Public.GatewayPort || (other.Public!=nil && other.Public.GatewayPort==s.Public.GatewayPort)) {
            return errors.New("Порт шлюза уже назначен другому серверу")
        }
    }
    return nil
}

func simpleMinecraftProperties(content string) (map[string]string,error) {
    properties:=map[string]string{}
    for _,line:=range strings.Split(content,"\n") {
        line=strings.TrimLeft(strings.TrimSuffix(line,"\r")," \t\f")
        if strings.ContainsRune(line,'\r') { return nil,errors.New("Неоднозначные разделители строк в server.properties") }
        if line=="" || strings.HasPrefix(line,"#") || strings.HasPrefix(line,"!") { continue }
        key,value,ok:=strings.Cut(line,"=")
        if !ok || key=="" || strings.HasSuffix(line,"\\") || strings.ContainsRune(line,'\r') {
            return nil,errors.New("Для публичного доступа используйте однозначный формат server.properties: ключ=значение без продолжений строк")
        }
        for _,ch:=range key {
            if !(ch>='a'&&ch<='z' || ch>='A'&&ch<='Z' || ch>='0'&&ch<='9' || ch=='.' || ch=='_' || ch=='-') {
                return nil,errors.New("Неоднозначный ключ server.properties; проверьте настройки")
            }
        }
        if _,exists:=properties[key];exists { return nil,fmt.Errorf("Повторяющийся параметр: %s",key) }
        properties[key]=strings.TrimLeft(value," \t\f")
    }
    return properties,nil
}

func (a *App) publicStartupError(s Server) error {
    if !a.managedMinecraft(s) || s.Port<1 || s.Port==8788 {
        return errors.New("Публичный шлюз поддерживает ванильные серверы Minecraft, установленные Hostforge")
    }
    if len(s.Args)!=4 || !strings.HasPrefix(s.Args[0],"-Xmx") || s.Args[1]!="-jar" || !allowedJar(s.Args[2]) || s.Args[3]!="nogui" {
        return errors.New("Для публичного доступа используйте стандартные аргументы запуска Hostforge")
    }
    memory:=strings.TrimPrefix(s.Args[0],"-Xmx")
    if len(memory)<2 || (memory[len(memory)-1]!='M' && memory[len(memory)-1]!='G') {
        return errors.New("Неожиданный формат параметра памяти")
    }
    if v,err:=strconv.Atoi(memory[:len(memory)-1]);err!=nil || v<1 { return errors.New("Неожиданный параметр памяти") }
    root,err:=os.OpenRoot(s.Directory)
    if err!=nil { return errors.New("Не удалось открыть папку Minecraft") }
    defer root.Close()
    doc,_,err:=readConfig(root,"server.properties")
    if err!=nil || !doc.Exists { return errors.New("Не удалось прочитать server.properties") }
    p,err:=simpleMinecraftProperties(doc.Content)
    if err!=nil { return err }
    if p["online-mode"]!="true" {
        return errors.New("Для публичного доступа требуется online-mode=true. Остановите игру, сохраните настройки и запустите сервер снова")
    }
    if p["server-port"]!=strconv.Itoa(s.Port) { return errors.New("server-port должен совпадать с игровым портом в Hostforge") }
    if ip:=p["server-ip"];ip!="" && ip!="127.0.0.1" && ip!="0.0.0.0" {
        return errors.New("Шлюз требует доступа к Minecraft через 127.0.0.1")
    }
    if value,exists:=p["enable-rcon"];exists && value!="false" { return errors.New("Отключите RCON (enable-rcon=false) перед публикацией") }
    if value,exists:=p["prevent-proxy-connections"];exists && value!="false" { return errors.New("Для игрового туннеля требуется prevent-proxy-connections=false") }
    return nil
}

func (a *App) publicState(s Server) PublicState {
    p:=PublicState{Available:a.managedMinecraft(s) && s.Port!=0 && s.Port!=8788,Configured:s.Public!=nil}
    if s.Public!=nil {
        p.Origin=net.JoinHostPort("127.0.0.1",strconv.Itoa(s.Public.GatewayPort))
    }
    if g:=a.publicGateways[s.ID];g!=nil {
        p.Reserved=g.reserved()
        p.Enabled,p.Connections=g.state()
    }
    if !p.Available { p.Reason="Публичный шлюз пока доступен только для управляемого Minecraft Java";return p }
    if rt:=a.running[s.ID];rt==nil || rt.stopping {
        p.Reason="Запустите Minecraft с включённой проверкой аккаунтов"
    } else if rt.publicError!="" {
        p.Reason=rt.publicError
    } else {
        p.Ready=true
        if p.Enabled { p.Reason="Шлюз принимает Minecraft-подключения; внешний маршрут проверяется отдельно" } else if s.Public==nil {
            p.Reason="Настройте отдельный порт шлюза"
        } else if !p.Reserved {
            p.Reason="Порт шлюза не зарезервирован; проверьте конфликт портов"
        } else { p.Reason="Шлюз отключён; порт зарезервирован" }
    }
    return p
}

func (a *App) reservePublicGateway(s Server) (*publicGateway,error) {
    if s.Public==nil { return nil,errors.New("Сначала сохраните настройки шлюза") }
    if current:=a.publicGateways[s.ID];current!=nil && current.reserved() { return current,nil }
    g,err:=newPublicGateway(s.Public.GatewayPort,s.Port)
    if err!=nil { return nil,fmt.Errorf("Не удалось зарезервировать порт %d: %w",s.Public.GatewayPort,err) }
    if a.publicGateways==nil { a.publicGateways=make(map[string]*publicGateway) }
    a.publicGateways[s.ID]=g
    return g,nil
}

func (a *App) reservePublicGateways() {
    for _,s:=range a.servers {
        if s.Public==nil { continue }
        if _,err:=a.reservePublicGateway(s);err!=nil { log.Printf("Шлюз %s не зарезервирован: %v",s.ID,err) }
    }
}

func (a *App) disablePublic(sID string) {
    if g:=a.publicGateways[sID];g!=nil { g.disable() }
}

func (a *App) closePublicGateways() {
    a.mu.Lock()
    defer a.mu.Unlock()
    for id,g:=range a.publicGateways { g.close();delete(a.publicGateways,id) }
}

func (a *App) publicAPI(w http.ResponseWriter,r *http.Request,i int) {
    s:=a.servers[i]
    if r.Method=="GET" { reply(w,a.publicState(s));return }
    if a.shuttingDown { http.Error(w,"Hostforge завершает работу",409);return }
    if r.Method=="DELETE" {
        a.disablePublic(s.ID)
        reply(w,a.publicState(s))
        return
    }
    if r.Method=="PUT" { a.configurePublic(w,r,i);return }
    if !a.managedMinecraft(s) || s.Port<=0 || s.Port==8788 {
        http.Error(w,"Публичный шлюз доступен для Minecraft, установленного Hostforge",400)
        return
    }
    if r.Method!="POST" { http.Error(w,"Метод запроса не поддерживается",405);return }
    var req struct { Consent bool `json:"consent"` }
    dec:=json.NewDecoder(http.MaxBytesReader(w,r.Body,1024))
    var extra any
    if dec.Decode(&req)!=nil || dec.Decode(&extra)!=io.EOF || !req.Consent {
        http.Error(w,"Подтвердите открытие игрового доступа через внешний туннель",400);return
    }
    rt:=a.running[s.ID]
    if rt==nil || rt.stopping {
        http.Error(w,"Сначала запустите Minecraft",409);return
    }
    if rt.publicError!="" { http.Error(w,rt.publicError,409);return }
    if err:=a.publicStartupError(s);err!=nil { http.Error(w,err.Error(),409);return }
    if s.Public==nil { http.Error(w,"Сначала сохраните настройки шлюза",400);return }
    if err:=publicPortConflict(a.servers,s);err!=nil { http.Error(w,err.Error(),409);return }
    if status,_:=minecraftStatus(s.Port);status.State!="responding" {
        http.Error(w,"Minecraft не ответил локальным запросом статуса. Дождитесь загрузки мира и проверьте enable-status=true",409);return
    }
    g,err:=a.reservePublicGateway(s)
    if err==nil { err=g.enable() }
    if err!=nil { http.Error(w,err.Error(),409);return }
    reply(w,a.publicState(s))
}

func (a *App) configurePublic(w http.ResponseWriter,r *http.Request,i int) {
    old:=a.servers[i]
    var req struct {
        GatewayPort int `json:"gateway_port"`
        Address string `json:"address"`
        ConfirmDetach bool `json:"confirm_detach"`
    }
    dec:=json.NewDecoder(http.MaxBytesReader(w,r.Body,4096))
    var extra any
    if dec.Decode(&req)!=nil || dec.Decode(&extra)!=io.EOF { http.Error(w,"Некорректные настройки публичного доступа",400);return }
    next:=old
    req.Address=strings.TrimSpace(req.Address)
    if req.GatewayPort==0 {
        if req.Address!="" { http.Error(w,"Для сброса удалите адрес",400);return }
        next.Public=nil
    } else { next.Public=&PublicSettings{GatewayPort:req.GatewayPort,Address:req.Address} }
    oldPort:=0
    if old.Public!=nil { oldPort=old.Public.GatewayPort }
    current:=a.publicGateways[old.ID]
    if oldPort!=0 && oldPort!=req.GatewayPort {
        enabled:=false
        if current!=nil { enabled,_=current.state() }
        if enabled || !req.ConfirmDetach {
            http.Error(w,"Отключите шлюз и подтвердите удаление или выключение старого внешнего туннеля",409);return
        }
    }
    if next.Public!=nil && !a.managedMinecraft(next) { http.Error(w,"Публичный шлюз доступен для Minecraft, установленного Hostforge",400);return }
    if next.Public!=nil && oldPort!=req.GatewayPort && a.activeInstall() { http.Error(w,"Дождитесь завершения установки или обновления",409);return }
    if err:=validatePublicSettings(next);err!=nil { http.Error(w,err.Error(),400);return }
    if err:=publicPortConflict(a.servers,next);err!=nil { http.Error(w,err.Error(),409);return }
    var replacement *publicGateway
    if next.Public!=nil && (current==nil || !current.reserved() || oldPort!=req.GatewayPort) {
        var err error
        replacement,err=newPublicGateway(req.GatewayPort,next.Port)
        if err!=nil { http.Error(w,"Не удалось зарезервировать порт шлюза: "+err.Error(),409);return }
    }
    a.servers[i]=next
    if err:=a.save();err!=nil {
        a.servers[i]=old
        if replacement!=nil { replacement.close() }
        http.Error(w,"Не удалось сохранить настройки: "+err.Error(),500);return
    }
    if next.Public==nil || replacement!=nil {
        if current!=nil { current.close() }
        delete(a.publicGateways,old.ID)
    }
    if replacement!=nil {
        if a.publicGateways==nil { a.publicGateways=make(map[string]*publicGateway) }
        a.publicGateways[old.ID]=replacement
    }
    reply(w,a.publicState(next))
}

func (a *App) publicCheckAPI(w http.ResponseWriter,r *http.Request) {
    if r.Method!="POST" { http.Error(w,"Метод запроса не поддерживается",405);return }
    parts:=strings.Split(strings.TrimPrefix(r.URL.Path,"/api/servers/"),"/")
    if len(parts)!=2 || !validID(parts[0]) || parts[1]!="public-check" { http.Error(w,"Ресурс не найден",404);return }
    a.mu.Lock()
    ident:=parts[0]
    var s Server
    for _,candidate:=range a.servers { if candidate.ID==ident { s=candidate;break } }
    if s.ID=="" { a.mu.Unlock();http.Error(w,"Сервер не найден",404);return }
    g:=a.publicGateways[ident]
    if a.shuttingDown || s.Public==nil || s.Public.Address=="" || g==nil {
        a.mu.Unlock();http.Error(w,"Укажите публичный адрес и включите шлюз",409);return
    }
    enabled,_:=g.state()
    if !enabled {
        a.mu.Unlock();http.Error(w,"Включите шлюз перед проверкой",409);return
    }
    raw:=s.Public.Address
    a.mu.Unlock()
    ctx,cancel:=context.WithTimeout(r.Context(),8*time.Second)
    defer cancel()
    dialer:=net.Dialer{Timeout:2*time.Second}
    result:=checkPublicEndpoint(ctx,raw,g,net.DefaultResolver,dialer.DialContext)
    a.mu.Lock()
    current:=false
    for _,candidate:=range a.servers {
        if candidate.ID==ident && candidate.Public!=nil && candidate.Public.Address==raw && a.publicGateways[ident]==g { current=true;break }
    }
    enabled,_=g.state()
    current=current && enabled && !a.shuttingDown
    a.mu.Unlock()
    if !current { http.Error(w,"Настройки изменились во время проверки; выполните её заново",409);return }
    reply(w,result)
}
