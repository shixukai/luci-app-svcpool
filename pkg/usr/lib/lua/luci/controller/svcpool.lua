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
function state()
 http.prepare_content("application/json")
 http.write(json.stringify({saved=fs.readfile("/etc/svcpool/config.json"),mode=fs.readfile(dir.."mode") or "offline",data=json.parse(fs.readfile(dir.."status") or "{}")}))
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
 elseif op=="save" then
  local body=http.formvalue("config") or ""
  local payload=json.parse(body)
  if http.formvalue("schema")~="5" or type(payload)~="table" or
     type(payload.Related)~="table" or type(payload.Triggers)~="table" or
     type(payload.DirectLinks)~="table" or type(payload.LinkSeconds)~="number" or
     type(payload.Affinity)~="table" or type(payload.ProtectDefault)~="boolean" or type(payload.SelectedRoutes)~="table" or type(payload.BackupRoutes)~="table" then
   http.prepare_content("text/plain")
   http.write("请刷新页面后再保存，以免覆盖已选节点和关联规则")
   return
  end
  local path="/etc/svcpool/new."..nixio.getpid()
  local f=nixio.open(path,nixio.open_flags("wronly","creat","excl"),"600")
  if f then
   f:writeall(body)
   f:close()
   result="规则不合法，请检查域名格式、跨规则重复、关联域名、会话组、时间范围和节点"
   if #body<60000 and require("luci.sys").call("/etc/svcpool/pool "..require("luci.util").shellquote(path))==0 then
    local file="/etc/svcpool/config.json"
    local layout=http.formvalue("layout") or ""
    local lock=dir.."save.lock"
    if not fs.mkdir(lock) then result="正在保存，请稍后重试"
    else
     local ok=pcall(function()
      local quote=require("luci.util").shellquote
      if http.formvalue("base")~=fs.readfile(file) then result="规则已变化，请刷新后再保存"
      elseif #layout>8000 or require("luci.sys").call("/etc/svcpool/pool --check-layout "..quote(path).." "..quote(layout))~=0 then result="节点已变化，请刷新后重新选择"
      elseif fs.copy(file,file..".last") and fs.rename(path,file) then result="已保存，代理规则约 10 秒生效，直连规则每 30 秒检查并解析地址" else result="写入失败" end
     end)
     fs.rmdir(lock)
     if not ok then result="保存失败，请刷新重试" end
    end
   end
   fs.unlink(path)
  end
 end
 http.prepare_content("text/plain")
 http.write(result)
end
