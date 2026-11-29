package main

import (
    "bufio"
    "bytes"
    "context"
    "encoding/binary"
    "errors"
    "io"
    "net"
    "strconv"
    "sync"
    "time"
)

const publicConnectionLimit = 96
const publicIdleTimeout = 2*time.Minute

type gatewaySession struct {
    client net.Conn
    upstream net.Conn
}

type publicGateway struct {
    listener net.Listener
    target string
    mu sync.Mutex
    closed bool
    enabled bool
    sessions map[*gatewaySession]struct{}
    ctx context.Context
    cancel context.CancelFunc
    probe uint32
    probeSeen bool
    lastCheck time.Time
}

func newPublicGateway(port, gamePort int) (*publicGateway,error) {
    if gamePort<1 || gamePort>65535 || gamePort==8788 || port==gamePort || port==8788 || port<0 || port>65535 {
        return nil,errors.New("Недопустимые порты шлюза и игры")
    }
    l,err:=net.Listen("tcp4",net.JoinHostPort("127.0.0.1",strconv.Itoa(port)))
    if err!=nil { return nil,err }
    ctx,cancel:=context.WithCancel(context.Background())
    g:=&publicGateway{listener:l,target:net.JoinHostPort("127.0.0.1",strconv.Itoa(gamePort)),sessions:make(map[*gatewaySession]struct{}),ctx:ctx,cancel:cancel}
    go g.accept()
    return g,nil
}

func (g *publicGateway) accept() {
    defer g.close()
    for {
        conn,err:=g.listener.Accept()
        if err!=nil { return }
        g.mu.Lock()
        if g.closed || !g.enabled || len(g.sessions)>=publicConnectionLimit {
            g.mu.Unlock()
            conn.Close()
            continue
        }
        session:=&gatewaySession{client:conn}
        g.sessions[session]=struct{}{}
        g.mu.Unlock()
        go g.forward(session)
    }
}

func (g *publicGateway) close() {
    g.mu.Lock()
    defer g.mu.Unlock()
    if g.closed { return }
    g.closed=true
    g.cancel()
    g.listener.Close()
    for s:=range g.sessions {
        s.client.Close()
        if s.upstream!=nil { s.upstream.Close() }
    }
}

func (g *publicGateway) enable() error {
    g.mu.Lock()
    defer g.mu.Unlock()
    if g.closed { return errors.New("Не удалось открыть шлюз") }
    g.enabled=true
    return nil
}

func (g *publicGateway) disable() {
    g.mu.Lock()
    defer g.mu.Unlock()
    g.enabled=false
    g.probe,g.probeSeen=0,false
    for s:=range g.sessions {
        s.client.Close()
        if s.upstream!=nil { s.upstream.Close() }
        delete(g.sessions,s)
    }
}

func (g *publicGateway) reserved() bool {
    g.mu.Lock()
    defer g.mu.Unlock()
    return !g.closed
}

func (g *publicGateway) state() (bool,int) {
    g.mu.Lock()
    defer g.mu.Unlock()
    return !g.closed && g.enabled,len(g.sessions)
}

func (g *publicGateway) forward(s *gatewaySession) {
    defer func(){
        g.mu.Lock()
        delete(g.sessions,s)
        s.client.Close()
        if s.upstream!=nil { s.upstream.Close() }
        g.mu.Unlock()
    }()
    s.client.SetReadDeadline(time.Now().Add(8*time.Second))
    reader:=bufio.NewReaderSize(s.client,4096)
    packet,protocol,state,err:=readGatewayHandshake(reader)
    if err!=nil { return }
    dialer:=net.Dialer{Timeout:2*time.Second}
    upstream,err:=dialer.DialContext(g.ctx,"tcp4",g.target)
    if err!=nil { return }
    g.mu.Lock()
    _,current:=g.sessions[s]
    if g.closed || !g.enabled || !current {
        g.mu.Unlock()
        upstream.Close()
        return
    }
    s.upstream=upstream
    if g.probe!=0 && protocol==g.probe && state==1 { g.probeSeen=true }
    g.mu.Unlock()
    upstream.SetWriteDeadline(time.Now().Add(5*time.Second))
    if _,err:=upstream.Write(mcPacket(packet));err!=nil { return }
    s.client.SetReadDeadline(time.Time{})
    upstream.SetWriteDeadline(time.Time{})
    done:=make(chan struct{},2)
    go func(){
        gatewayCopy(upstream,s.client,reader)
        done<-struct{}{}
    }()
    go func(){
        gatewayCopy(s.client,upstream,upstream)
        done<-struct{}{}
    }()
    <-done
    s.client.Close()
    upstream.Close()
    <-done
}

func gatewayCopy(dst,src net.Conn,r io.Reader) {
    buf:=make([]byte,32<<10)
    for {
        if err:=src.SetReadDeadline(time.Now().Add(publicIdleTimeout));err!=nil { return }
        n,err:=r.Read(buf)
        if n>0 {
            if dst.SetWriteDeadline(time.Now().Add(publicIdleTimeout))!=nil { return }
            if _,writeErr:=dst.Write(buf[:n]);writeErr!=nil { return }
        }
        if err!=nil { return }
    }
}

func readGatewayHandshake(r *bufio.Reader) ([]byte,uint32,uint32,error) {
    n,err:=readVarInt(r)
    if err!=nil || n==0 || n>4096 { return nil,0,0,errors.New("Некорректный размер подключения Minecraft") }
    packet:=make([]byte,n)
    if _,err:=io.ReadFull(r,packet);err!=nil { return nil,0,0,err }
    data:=bytes.NewReader(packet)
    typ,err:=readVarInt(data)
    if err!=nil || typ!=0 { return nil,0,0,errors.New("Неизвестный пакет Minecraft") }
    protocol,err:=readVarInt(data)
    if err!=nil { return nil,0,0,err }
    hostSize,err:=readVarInt(data)
    if err!=nil || hostSize==0 || hostSize>1024 || int(hostSize)+3>data.Len() { return nil,0,0,errors.New("Некорректный адрес Minecraft") }
    if _,err:=data.Seek(int64(hostSize),io.SeekCurrent);err!=nil { return nil,0,0,err }
    var port uint16
    if err:=binary.Read(data,binary.BigEndian,&port);err!=nil { return nil,0,0,err }
    state,err:=readVarInt(data)
    if err!=nil || (state!=1 && state!=2 && state!=3) || data.Len()!=0 { return nil,0,0,errors.New("Некорректное рукопожатие Minecraft") }
    return packet,protocol,state,nil
}

func (g *publicGateway) beginProbe(value uint32) error {
    g.mu.Lock()
    defer g.mu.Unlock()
    if g.closed || !g.enabled || g.probe!=0 { return errors.New("Шлюз выключен или проверка уже выполняется") }
    if time.Since(g.lastCheck)<10*time.Second { return errors.New("Повторите проверку не раньше чем через 10 секунд") }
    g.probe,g.probeSeen,g.lastCheck=value,false,time.Now()
    return nil
}

func (g *publicGateway) finishProbe(value uint32) bool {
    g.mu.Lock()
    defer g.mu.Unlock()
    if g.probe!=value { return false }
    seen:=g.probeSeen && !g.closed && g.enabled
    g.probe,g.probeSeen=0,false
    return seen
}
