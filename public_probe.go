package main

import (
    "context"
    "crypto/rand"
    "encoding/binary"
    "errors"
    "fmt"
    "net"
    "net/netip"
    "strconv"
    "strings"
    "time"
)

type joinAddress struct {
    host string
    port int
    explicit bool
}

type publicResolver interface {
    LookupIPAddr(context.Context,string) ([]net.IPAddr,error)
    LookupSRV(context.Context,string,string,string) (string,[]*net.SRV,error)
}

func parseJoinAddress(raw string) (joinAddress,error) {
    raw=strings.TrimSpace(raw)
    if raw=="" || len(raw)>260 || strings.Count(raw,":")>1 {
        return joinAddress{},errors.New("Укажите домен или IPv4, при необходимости с портом")
    }
    host,portText,explicit:=strings.Cut(raw,":")
    host=strings.ToLower(strings.TrimSuffix(host,"."))
    port:=25565
    if explicit {
        n,err:=strconv.Atoi(portText)
        if err!=nil || n<1 || n>65535 || strconv.Itoa(n)!=portText { return joinAddress{},errors.New("Неверный публичный порт") }
        port=n
    }
    if ip,err:=netip.ParseAddr(host);err==nil {
        if !publicIPv4(ip) { return joinAddress{},errors.New("Требуется публичный IPv4 или доменное имя") }
    } else if !validPublicHost(host) {
        return joinAddress{},errors.New("Укажите полное доменное имя без URL и пробелов")
    }
    return joinAddress{host:host,port:port,explicit:explicit},nil
}

func validPublicHost(host string) bool {
    if len(host)>253 || !strings.Contains(host,".") { return false }
    onlyDigits:=true
    for _,part:=range strings.Split(host,".") {
        if len(part)==0 || len(part)>63 || part[0]=='-' || part[len(part)-1]=='-' { return false }
        for _,c:=range part {
            if c>='a' && c<='z' || c=='-' { onlyDigits=false;continue }
            if c<'0' || c>'9' { return false }
        }
    }
    return !onlyDigits
}

var blockedPublicPrefixes=[]netip.Prefix{
    netip.MustParsePrefix("0.0.0.0/8"),
    netip.MustParsePrefix("100.64.0.0/10"),
    netip.MustParsePrefix("192.0.0.0/24"),
    netip.MustParsePrefix("192.0.2.0/24"),
    netip.MustParsePrefix("192.88.99.0/24"),
    netip.MustParsePrefix("198.18.0.0/15"),
    netip.MustParsePrefix("198.51.100.0/24"),
    netip.MustParsePrefix("203.0.113.0/24"),
    netip.MustParsePrefix("240.0.0.0/4"),
}

func publicIPv4(ip netip.Addr) bool {
    ip=ip.Unmap()
    if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() { return false }
    for _,prefix:=range blockedPublicPrefixes {
        if prefix.Contains(ip) { return false }
    }
    return true
}

func resolvePublic(ctx context.Context,addr joinAddress,resolver publicResolver) (string,int,[]netip.Addr,error) {
    host,port:=addr.host,addr.port
    if ip,err:=netip.ParseAddr(host);err==nil {
        if publicIPv4(ip) { return host,port,[]netip.Addr{ip.Unmap()},nil }
        return "",0,nil,errors.New("Локальные и служебные адреса запрещены")
    }
    if !addr.explicit {
        _,records,err:=resolver.LookupSRV(ctx,"minecraft","tcp",host)
        if err==nil && len(records)>0 {
            rec:=records[0]
            if rec==nil || rec.Port==0 { return "",0,nil,errors.New("Некорректная запись SRV") }
            host=strings.ToLower(strings.TrimSuffix(rec.Target,"."))
            if !validPublicHost(host) { return "",0,nil,errors.New("Некорректный домен SRV") }
            port=int(rec.Port)
        }
    }
    found,err:=resolver.LookupIPAddr(ctx,host)
    if err!=nil { return "",0,nil,errors.New("Не удалось получить адрес DNS") }
    ips:=[]netip.Addr{}
    seen:=map[netip.Addr]bool{}
    for _,value:=range found {
        ip,ok:=netip.AddrFromSlice(value.IP)
        if !ok { continue }
        ip=ip.Unmap()
        if !publicIPv4(ip) { continue }
        if !seen[ip] && len(ips)<4 { ips=append(ips,ip);seen[ip]=true }
    }
    if len(ips)==0 { return "",0,nil,errors.New("DNS не вернул допустимый публичный IPv4") }
    return host,port,ips,nil
}

type publicCheckResult struct {
    State string `json:"state"`
    Message string `json:"message"`
    CheckedAt time.Time `json:"checked_at"`
    Version string `json:"version,omitempty"`
}

func checkPublicEndpoint(ctx context.Context,raw string,g *publicGateway,resolver publicResolver,dial func(context.Context,string,string)(net.Conn,error)) publicCheckResult {
    result:=publicCheckResult{State:"failed",CheckedAt:time.Now().UTC()}
    addr,err:=parseJoinAddress(raw)
    if err!=nil { result.Message=err.Error();return result }
    var nonceBytes [4]byte
    if _,err:=rand.Read(nonceBytes[:]);err!=nil { result.Message="Не удалось создать идентификатор проверки";return result }
    nonce:=uint32(0x40000000)|(binary.BigEndian.Uint32(nonceBytes[:])&0x3fffffff)
    if err:=g.beginProbe(nonce);err!=nil { result.State="busy";result.Message=err.Error();return result }
    defer g.finishProbe(nonce)
    _,port,ips,err:=resolvePublic(ctx,addr,resolver)
    if err!=nil { result.Message=err.Error();return result }
    for _,ip:=range ips {
        if ctx.Err()!=nil { break }
        conn,err:=dial(ctx,"tcp4",net.JoinHostPort(ip.String(),strconv.Itoa(port)))
        if err!=nil { continue }
        deadline:=time.Now().Add(2*time.Second)
        if d,ok:=ctx.Deadline();ok && d.Before(deadline) { deadline=d }
        conn.SetDeadline(deadline)
        status:=queryMinecraft(conn,addr.host,port,nonce)
        conn.Close()
        if status.State=="responding" {
            result.Version=status.Version
            if g.finishProbe(nonce) {
                result.State,result.Message="confirmed",fmt.Sprintf("Внешний адрес вернул ответ Minecraft через этот шлюз (версия: %s). Подключение игрока проверьте из другой сети.",status.Version)
            } else {
                result.State,result.Message="other","Внешний адрес отвечает как Minecraft, но прохождение через этот шлюз не подтверждено. Проверьте назначение туннеля."
            }
            return result
        }
    }
    result.Message="Нет ответа Minecraft по внешнему адресу. Проверьте агент, назначенный порт и состояние туннеля."
    return result
}
