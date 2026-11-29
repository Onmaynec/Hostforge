package main

import (
    "bufio"
    "context"
    "encoding/binary"
    "encoding/json"
    "io"
    "net"
    "os"
    "path/filepath"
    "strconv"
    "testing"
    "time"
)

func testMinecraftListener(t *testing.T) net.Listener {
    t.Helper()
    l,err:=net.Listen("tcp4","127.0.0.1:0")
    if err!=nil { t.Fatal(err) }
    t.Cleanup(func(){l.Close()})
    go func(){
        for {
            conn,err:=l.Accept()
            if err!=nil { return }
            go func(c net.Conn){
                defer c.Close()
                c.SetDeadline(time.Now().Add(5*time.Second))
                r:=bufio.NewReader(c)
                _,_,state,err:=readGatewayHandshake(r)
                if err!=nil { return }
                if state==1 {
                    req:=make([]byte,2)
                    if _,err:=io.ReadFull(r,req);err!=nil { return }
                    status:=[]byte(`{"version":{"name":"Test Minecraft","protocol":767},"players":{"max":20,"online":0}}`)
                    c.Write(mcPacket(append(appendVarInt([]byte{0},uint32(len(status))),status...)))
                } else { io.Copy(c,r) }
            }(conn)
        }
    }()
    return l
}

func listenerPort(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }

func testGatewayLogin(port int) []byte {
    host:="test.example"
    packet:=appendVarInt([]byte{0},767)
    packet=appendVarInt(packet,uint32(len(host)))
    packet=append(packet,host...)
    packet=binary.BigEndian.AppendUint16(packet,uint16(port))
    packet=append(packet,2)
    return mcPacket(packet)
}

func TestPublicGatewayLifecycle(t *testing.T) {
    game:=testMinecraftListener(t)
    g,err:=newPublicGateway(0,listenerPort(game))
    if err!=nil { t.Fatal(err) }
    defer g.close()
    port:=listenerPort(g.listener)
    addr:=g.listener.Addr().String()
    if r,_:=minecraftStatus(port);r.State=="responding" { t.Fatal("шлюз включён без согласия") }
    if err:=g.enable();err!=nil { t.Fatal(err) }
    if r,_:=minecraftStatus(port);r.State!="responding" { t.Fatal(r) }
    conn,err:=net.DialTimeout("tcp4",addr,time.Second)
    if err!=nil { t.Fatal(err) }
    defer conn.Close()
    conn.SetDeadline(time.Now().Add(2*time.Second))
    if _,err:=conn.Write(append(testGatewayLogin(port),[]byte("login")...));err!=nil { t.Fatal(err) }
    buf:=make([]byte,5)
    if _,err:=io.ReadFull(conn,buf);err!=nil || string(buf)!="login" { t.Fatalf("передача: %q %v",buf,err) }
    g.disable()
    if _,err:=conn.Read(buf);err==nil { t.Fatal("соединение не закрыто") }
    if enabled,n:=g.state();enabled||n!=0 { t.Fatal(enabled,n) }
    if l,err:=net.Listen("tcp4",addr);err==nil { l.Close();t.Fatal("порт не зарезервирован") }
    if r,_:=minecraftStatus(port);r.State=="responding" { t.Fatal("шлюз пропускает после отключения") }
    if err:=g.enable();err!=nil { t.Fatal(err) }
    if r,_:=minecraftStatus(port);r.State!="responding" { t.Fatal(r) }
}

type testPublicResolver struct { ip string; srv []*net.SRV }
func (r testPublicResolver) LookupIPAddr(context.Context,string)([]net.IPAddr,error) {
    return []net.IPAddr{{IP:net.ParseIP(r.ip)}},nil
}
func (r testPublicResolver) LookupSRV(context.Context,string,string,string)(string,[]*net.SRV,error) {
    return "",r.srv,nil
}

func TestPublicRouteCheck(t *testing.T) {
    game:=testMinecraftListener(t)
    resolver:=testPublicResolver{ip:"8.8.8.8",srv:[]*net.SRV{{Target:"tunnel.example.",Port:32123}}}
    for _,direct:=range []bool{false,true} {
        g,err:=newPublicGateway(0,listenerPort(game))
        if err!=nil { t.Fatal(err) }
        t.Cleanup(g.close)
        if err:=g.enable();err!=nil { t.Fatal(err) }
        dial:=func(ctx context.Context,network,addr string)(net.Conn,error) {
            if addr!="8.8.8.8:32123" { t.Fatalf("не учтён SRV: %s",addr) }
            target:=g.listener.Addr().String()
            if direct { target=game.Addr().String() }
            return (&net.Dialer{}).DialContext(ctx,network,target)
        }
        ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second)
        result:=checkPublicEndpoint(ctx,"my.example",g,resolver,dial)
        cancel()
        expected:="confirmed"
        if direct { expected="other" }
        if result.State!=expected { t.Fatalf("маршрут %v: %+v",direct,result) }
    }
    for _,addr:=range []string{"127.0.0.1","192.168.1.1","10.1.2.3","100.64.1.2","169.254.1.1","https://example.com","example.com:0","example.com:65536","[::1]:25565"} {
        if _,err:=parseJoinAddress(addr);err==nil { t.Fatalf("принят %s",addr) }
    }
    a,err:=parseJoinAddress("my.example:12345")
    if err!=nil { t.Fatal(err) }
    _,port,_,err:=resolvePublic(context.Background(),a,resolver)
    if err!=nil||port!=12345 { t.Fatal(port,err) }
    if _,_,_,err:=resolvePublic(context.Background(),a,testPublicResolver{ip:"127.0.0.1"});err==nil { t.Fatal("DNS разрешил локальный адрес") }
}

func TestPublicConfigAndAPI(t *testing.T) {
    a,s:=managedFixture(t)
    game:=testMinecraftListener(t)
    s.Port=listenerPort(game)
    s.Args=[]string{"-Xmx1024M","-jar","server.jar","nogui"}
    a.servers[0]=s
    a.running=map[string]*Runtime{s.ID:{publicError:"проверка аккаунтов выключена"}}
    t.Cleanup(a.closePublicGateways)
    config:="online-mode=true\nserver-port="+strconv.Itoa(s.Port)+"\nserver-ip=127.0.0.1\nenable-rcon=false\nprevent-proxy-connections=false\n"
    write:=func(content string){if err:=os.WriteFile(filepath.Join(s.Directory,"server.properties"),[]byte(content),0600);err!=nil { t.Fatal(err) }}
    for _,suffix:=range []string{"online-mode=false\n","online\\u002dmode=false\n","# x\ronline-mode=false\n","enable-status=true\\\n"} {
        write(config+suffix)
        if err:=a.publicStartupError(s);err==nil { t.Fatalf("принят неоднозначный файл %q",suffix) }
    }
    write(config)
    if err:=a.publicStartupError(s);err!=nil { t.Fatal(err) }
    free,err:=net.Listen("tcp4","127.0.0.1:0")
    if err!=nil { t.Fatal(err) }
    port:=listenerPort(free)
    free.Close()
    path:="/api/servers/"+s.ID
    call:=func(method,route,body string,code int) {
        t.Helper()
        w:=request(a,method,path+route,body)
        if w.Code!=code { t.Fatalf("%s %s = %d, ожидался %d: %s",method,route,w.Code,code,w.Body.String()) }
    }
    call("PUT","/public",`{"gateway_port":8788}`,400)
    data,_:=json.Marshal(PublicSettings{GatewayPort:port,Address:"my.example"})
    call("PUT","/public",string(data),200)
    if p:=a.publicState(a.servers[0]);!p.Reserved||p.Enabled { t.Fatal(p) }
    call("POST","/public",`{}`,400)
    call("POST","/public",`{"consent":true}`,409)
    a.running[s.ID].publicError=""
    call("POST","/public",`{"consent":true}`,200)
    if p:=a.publicState(a.servers[0]);!p.Enabled { t.Fatal(p) }
    call("PUT","/public",`{"gateway_port":0,"confirm_detach":true}`,409)
    call("DELETE","/public","",200)
    if p:=a.publicState(a.servers[0]);p.Enabled||!p.Reserved { t.Fatal(p) }
    delete(a.running,s.ID)
    call("DELETE","","",409)
    call("PUT","/public",`{"gateway_port":0}`,409)
    a.closePublicGateways()
    b:=&App{root:a.root}
    if err:=b.loadRegistry();err!=nil { t.Fatal(err) }
    b.reservePublicGateways()
    t.Cleanup(b.closePublicGateways)
    if p:=b.publicState(b.servers[0]);!p.Reserved||p.Enabled { t.Fatal(p) }
    b.closePublicGateways()
    a.reservePublicGateways()
    call("PUT","/public",`{"gateway_port":0,"confirm_detach":true}`,200)
    if a.servers[0].Public!=nil { t.Fatal("привязка не сброшена") }
}
