module("luci.controller.svcpool",package.seeall)
function index()
 entry({"admin","services","svcpool"},template("svcpool"),"服务节点管理",61)
 entry({"admin","services","svcpool","state"},call("state")).leaf=true
 entry({"admin","services","svcpool","submit"},post("submit")).leaf=true
end
local nixio=require "nixio"
local fs=require "nixio.fs"
local http=require "luci.http"
local json=require "luci.jsonc"
local dir="/tmp/svcpool/"
local versions="/etc/svcpool/versions/"
local results={
 rolled="上次变更未通过加载检查，已自动恢复上一版",
 external="配置已被其他操作修改，未自动覆盖",
 upstream="上游配置暂不可用，保留当前配置，加载状态待验证"
}
local function directCounters()
 local file="/var/run/ceac-route.stats"
 local changed=fs.stat(file,"mtime")
 if not changed or os.time()-changed>90 then return nil end
 local counts={}
 for family,site,tcp,udp in (fs.readfile(file) or ""):gmatch("hits ([46]) (%d+) (%d+) (%d+)") do
  counts["v"..family]={site=site,tcp=tcp,udp=udp}
 end
 return counts
end
function state()
 http.prepare_content("application/json")
 http.write(json.stringify({direct=directCounters(),pending=fs.access(versions.."pending") and true or false,rollback=results[fs.readfile(versions.."result") or ""] or "",saved=fs.readfile("/etc/svcpool/config.json"),mode=fs.readfile(dir.."mode") or "offline",data=json.parse(fs.readfile(dir.."status") or "{}")}))
end
function submit()
 local op=http.formvalue("op")
 local result="无效请求"
 if op=="preview" then
  http.prepare_content("application/json")
  local body=http.formvalue("domains")
  if type(body)~="string" or #body>60000 then
   http.write(json.stringify({error="请求无效或域名过多"}))
   return
  end
  local path=dir.."preview."..nixio.getpid()
  local f=nixio.open(path,nixio.open_flags("wronly","creat","excl"),"600")
  local answer=nil
  if f then
   local ok=f:writeall(body)
   f:close()
   if ok then
    local success,raw=pcall(require("luci.sys").exec,"/etc/svcpool/pool --preview "..require("luci.util").shellquote(path))
    if success and raw and #raw>0 then answer=raw end
   end
   fs.unlink(path)
  end
  http.write(answer or json.stringify({error="检查失败。请核对域名格式、大小写和重复项。"}))
  return
 elseif op=="check" then
  result=fs.writefile(dir.."test","1") and "已请求检测，请等待当前轮次结束" or "请求失败"
 elseif op=="versions" then
  http.prepare_content("application/json")
  local ok,raw=pcall(require("luci.sys").exec,"/etc/svcpool/pool --versions")
  http.write(ok and raw and #raw>0 and raw or json.stringify({error="无法读取配置版本"}))
  return
 elseif op=="save" or op=="restore" then
  local base=http.formvalue("base")
  local layout=http.formvalue("layout")
  local id=op=="restore" and http.formvalue("id") or ""
  local body=op=="save" and http.formvalue("config") or ""
  local payload=op=="save" and type(body)=="string" and #body<60000 and json.parse(body)
  if http.formvalue("schema")~="6" or type(base)~="string" or #base>60000 or
     type(layout)~="string" or #layout>8000 or
     (op=="restore" and (type(id)~="string" or #id~=19 or not id:match("^%d+$"))) or
     (op=="save" and (type(payload)~="table" or type(payload.Budgets)~="table" or
     type(payload.Related)~="table" or type(payload.Triggers)~="table" or
     type(payload.DirectLinks)~="table" or type(payload.LinkSeconds)~="number" or
     type(payload.Affinity)~="table" or type(payload.ProtectDefault)~="boolean" or
     type(payload.SelectedRoutes)~="table" or type(payload.BackupRoutes)~="table")) then
   result="请刷新页面后再操作，以免覆盖节点、预算和关联规则"
  else
   local path=dir.."version."..nixio.getpid()
   local f=nixio.open(path,nixio.open_flags("wronly","creat","excl"),"600")
   result="版本操作失败，请刷新后核对"
   if f then
    local ok=f:writeall(json.stringify({Base=base,Layout=layout,ID=id,Config=body}))
    f:close()
    if ok then
     local success,raw=pcall(require("luci.sys").exec,"/etc/svcpool/pool --version-apply "..require("luci.util").shellquote(path))
     if success and raw and #raw>0 then result=raw end
    end
    fs.unlink(path)
   end
  end
 end
 http.prepare_content("text/plain")
 http.write(result)
end
