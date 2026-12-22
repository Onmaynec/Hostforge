package main

import (
 "os"
 "path/filepath"
 "testing"
)

func TestRemovalPreservesHistoryAndOriginalAfterRecovery(t *testing.T){
 s,root,old,_:=updateFixture(t)
 rec,err:=stageRemoval(root,s,old)
 if err!=nil{t.Fatal(err)}
 if !packagePending(s){t.Fatal("missing recovery marker")}
 if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
 if err:=rollbackPackages(root);err!=nil{t.Fatal(err)}
 if packagePending(s)||!receiptMatches(root,s,&old){t.Fatal("original not restored")}
 rec,err=stageRemoval(root,s,old);if err!=nil{t.Fatal(err)}
 if err:=applyRemoval(root,rec);err!=nil{t.Fatal(err)}
 if packagePending(s){t.Fatal("pending stage after removal")}
 if _,err:=root.Lstat(old.File);!os.IsNotExist(err){t.Fatal("JAR remains",err)}
 if _,err:=root.Lstat(receiptName(old.ProjectID));!os.IsNotExist(err){t.Fatal("metadata remains",err)}
 ids,err:=listHistory(root);if err!=nil||len(ids)!=1{t.Fatal(ids,err)}
 history,err:=openHistory(root,ids[0]);if err!=nil{t.Fatal(err)};defer history.Close()
 if _,err:=history.Lstat(removedJar);err!=nil{t.Fatal("missing archived JAR",err)}
 if _,err:=history.Lstat(removedMeta);err!=nil{t.Fatal("missing archived metadata",err)}
}
func TestRemovalRecoveryPreservesForeignFile(t *testing.T){
 s,root,old,_:=updateFixture(t)
 if _,err:=stageRemoval(root,s,old);err!=nil{t.Fatal(err)}
 if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
 if err:=root.WriteFile(old.File,[]byte("unrelated"),0600);err!=nil{t.Fatal(err)}
 if err:=rollbackPackages(root);err==nil{t.Fatal("foreign file overwritten")}
 b,err:=os.ReadFile(filepath.Join(s.Directory,"mods",old.File));if err!=nil||string(b)!="unrelated"{t.Fatal("foreign file lost",err)}
 if !packagePending(s){t.Fatal("recovery journal lost")}
 if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
 if err:=rollbackPackages(root);err!=nil{t.Fatal(err)}
 if !receiptMatches(root,s,&old){t.Fatal("recovery failed")}
}
func TestRemovalBlocksRequiredDependency(t *testing.T){
 plans:=map[string]extensionPlan{
  "A":{ProjectID:"A",VersionID:"V1",Dependencies:[]extensionDependency{{ProjectID:"B",VersionID:"V2",Kind:"required"}}},
  "B":{ProjectID:"B",VersionID:"V2"},
 }
 if blockers:=removalDependencyBlockers(plans,"B");len(blockers)==0{t.Fatal("required dependency allowed to be removed")}
 if blockers:=removalDependencyBlockers(plans,"A");len(blockers)!=0{t.Fatal("independent package blocked",blockers)}
}
func TestRemovalCannotProceedOnModifiedJar(t *testing.T){
 _,root,old,_:=updateFixture(t)
 if err:=root.Remove(old.File);err!=nil{t.Fatal(err)}
 if err:=root.WriteFile(old.File,[]byte("tampered"),0600);err!=nil{t.Fatal(err)}
 s:=Server{Game:"minecraft",MinecraftProfile:old.Profile,Version:old.GameVersion}
 if _,err:=stageRemoval(root,s,old);err==nil{t.Fatal("changed JAR accepted")}
}
