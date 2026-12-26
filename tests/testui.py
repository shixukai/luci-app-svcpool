"""Render a self-contained LuCI regression page on stdout, using fictional data."""

import json
from pathlib import Path
import re

template = Path("pkg/usr/lib/lua/luci/view/svcpool.htm").read_text(encoding="utf-8")
h = re.sub(r"<%.*?%>", "", template)
services = ("Gemini", "Antigravity", "ChatGPT", "Claude", "GitHub", "X")
nodes = [
    {
        "Name": f"Demo{index}",
        "Route": f"fake-main-{index}",
        "Weight": index * 7,
        "Backup": False,
    }
    for index in range(1, 6)
]
nodes.extend(
    {
        "Name": f"Spare{index}",
        "Route": f"fake-spare-{index}",
        "Weight": index * 3,
        "Backup": True,
        "SharedWith": "Demo5" if index == 2 else "",
    }
    for index in range(1, 4)
)
domains = {name: [f"{name.lower()}.test"] for name in services}
domains["X"].append("*.x.test")
config = {
    "Domains": domains,
    "Minutes": 12,
    "Interval": 240,
    "Exclude": {},
    "PausedRoutes": {"Antigravity": ["fake-main-4"]},
    "SelectedRoutes": {
        "X": [n["Route"] for n in nodes if not n["Backup"]],
        "Claude": ["missing-main"],
        "GitHub": ["fake-main-2", "missing-main"],
    },
    "BackupRoutes": {"Claude": ["fake-spare-1"], "GitHub": ["missing-spare"]},
}
checks = {
    f"{service}/{node['Name']}": {"Phase": "online", "Up": True}
    for service in (*services, "DNS", "HTTPS")
    for node in nodes
    if not node["Backup"]
}
for index, phase in enumerate(("online", "retry", "region", "recovering", "warmup"), 1):
    checks[f"Gemini/Demo{index}"] = {
        "Phase": phase, "Up": phase in ("online", "retry"), "OK": 1,
    }
checks["GitHub/Demo1"] = {"Phase": "offline", "Up": False}
checks["Antigravity/Demo1"] = {"Up": True, "Result": "404+404"}
del checks["DNS/Demo5"]
for node in nodes[5:]:
    checks["X/" + node["Name"]] = {
        "Phase": "online", "Up": True, "Active": 2, "Count": 58, "Bytes": 2 * 1024**2,
    }
s = {"Config": config, "Nodes": nodes, "Checks": checks, "Log": []}

h="""<!doctype html><html lang="zh"><meta charset="utf-8"><style>body{font:15px system-ui;margin:32px} td,th{padding:10px;text-align:left} td{border-bottom:1px solid #ddd} table{width:100%} summary{padding:8px} details{padding:4px} label{margin-right:16px} button{padding:8px} </style>
<script>
const seed="""+json.dumps(s)+""";seed.Last=Date.now()/1000;
let saved,checks=0,reads=0,okLayout=false;let accepted=false,confirms=0,saves=0;
let warning='';window.confirm=m=>{warning=m;if(m.includes('仅使用备用')||m.includes('缺失主节点')){confirms++;return accepted}return true};window.setInterval=fn=>window.poll=fn;
window.fetch=async (url,opts)=>{
 if(url.endsWith('state')){
   reads++;const state=JSON.parse(JSON.stringify({data:seed,mode:"active",saved:JSON.stringify(seed.Config)}));
   for(const key of ['SelectedRoutes','BackupRoutes'])
    for(const [k,v] of Object.entries(state.data.Config[key]))if(!v.length)state.data.Config[key][k]={};
   return {json:async()=>state}
 }
 if(opts.body.get('op')=='check')checks++;
 else {
  saves++;okLayout=opts.body.get("schema")==="2"&&opts.body.get('layout')===seed.Nodes.map(n=>n.Name+'='+n.Route+'='+n.Weight).join(',')&&opts.body.get('base')===JSON.stringify(seed.Config);
  seed.Config=saved=JSON.parse(opts.body.get('config'))
 }
 return {ok:true,text:async()=>"已保存"}
};
</script><body>"""+h+r"""
<script>
window.onerror=(m,u,l)=>document.body.dataset.reason=m+l;window.onunhandledrejection=e=>document.body.dataset.reason=String(e.reason.stack).slice(0,200);
setTimeout(async()=>{
const assert=(ok,msg)=>{if(!ok){document.body.setAttribute('data-fail',msg);throw Error(msg)}};
const s=id=>document.getElementById('sv'+id);
const panel=()=>s('rules').querySelector(':scope > div:not([hidden])');
const tab=k=>[...s('tabs').children].find(t=>t.textContent===k);
const boxes=()=>panel().querySelectorAll('input[type=checkbox]');
const text=()=>panel().querySelector('textarea');
assert(!s('save').disabled,'disabled');
assert([...s('matrix').rows].find(r=>r.cells[0].textContent==='HTTPS').cells[7].textContent==='未探测','diagnostic');
const xrow=()=>[...s('matrix').rows].find(r=>r.firstChild.textContent.startsWith('X'));
assert(boxes().length===8&&[...boxes()].slice(5).every(x=>!x.checked),'defaults');
assert(panel().textContent.includes('与 Demo5 共用')&&xrow().cells[6].textContent.includes('不探测'),'off');
assert(text().value.includes('*.x.test'),'x');
assert(!s('matrix').textContent.includes(seed.Nodes[3].Route),'privacy');
await s('save').onclick();assert(confirms===1&&!saved&&tab('Claude').getAttribute('aria-pressed')==='true','lostprimary');
assert(warning.includes('仅使用备用')&&warning.includes('Claude · 缺失主节点 1 个，备用节点 0 个'),'combined');
boxes()[0].click();boxes()[5].click();confirms=0;
await s('save').onclick();assert(!saved&&confirms===1&&!warning.includes('仅使用备用')&&warning.includes('GitHub · 缺失主节点 1 个，备用节点 1 个'),'partial');
assert(warning.includes('Claude · 缺失主节点 1 个')&&!warning.includes(seed.Nodes[1].Route),'labels');
accepted=true;confirms=0;
const row=[...document.querySelectorAll('tr')].find(r=>r.firstChild.textContent.startsWith('Antigravity'));
row.querySelector('button').click();
assert(!boxes()[3].checked,'legacy');
boxes()[3].click();
tab('X').click();
boxes().forEach(b=>b.checked=false);await s('save').onclick();assert(!saved,'empty');
boxes()[0].click();boxes()[2].click();text().value+='\nexample.test';await poll();assert(text().value.includes('example.test')&&!boxes()[3].checked,'draft');
s('test').click();assert(checks===1,'probe');
const before=reads;await s('save').onclick();
assert(confirms===1&&saved.SelectedRoutes.GitHub.length===1&&saved.SelectedRoutes.GitHub[0]===seed.Nodes[1].Route&&saved.BackupRoutes.GitHub.length===0,'removed');
accepted=false;confirms=0;
assert(okLayout&&reads>before&&s('msg').textContent.includes('回读'),'readback');
assert(saved.SelectedRoutes.X.length===2&&saved.SelectedRoutes.Antigravity.length===5&&saved.PausedRoutes.Antigravity.length===1,'selected');
assert(Object.keys(saved.Domains).every(k=>Array.isArray(saved.BackupRoutes[k])&&!saved.BackupRoutes[k].length),'blank');
boxes()[5].click();boxes()[6].click();await poll();assert(panel().textContent.includes('主备模式'),'mixed');
await s('save').onclick();assert(confirms===0&&saved.SelectedRoutes.X.length===2&&saved.BackupRoutes.X.length===2&&xrow().cells[6].textContent.includes('探测通过'),'mixedsave');
boxes()[5].click();await s('save').onclick();
const history=xrow().cells[6].textContent;
assert(history.includes('不探测')&&history.includes('既有连接 2 / 累计 58')&&history.includes('累计流量 2.0 MiB')&&!history.includes('探测通过'),'history');
boxes()[5].click();
boxes()[0].click();boxes()[2].click();assert(panel().textContent.includes('持续消耗备用额度'),'warning');
const prior=saves;await s('save').onclick();assert(confirms===1&&saves===prior&&saved.SelectedRoutes.X.length===2,'cancel');
accepted=true;await s('save').onclick();assert(confirms===2&&!saved.SelectedRoutes.X.length&&saved.BackupRoutes.X.length===2,'direct');
await poll();assert(xrow().cells[1].textContent.includes('未选用'),'emptyobject');await s('save').onclick();assert(confirms===2,'repeat');
boxes()[0].click();boxes()[2].click();await s('save').onclick();assert(confirms===2&&saved.SelectedRoutes.X.length===2,'restored');
s('name').value='DNS';s('new').click();assert(!tab('DNS'),'reserved');
s('name').value='自定义';s('new').click();assert([...boxes()].slice(5).every(b=>!b.checked),'newdefault');
boxes()[7].click();text().value='*.custom.test';await s('save').onclick();assert(saved.Domains['自定义'][0]==='*.custom.test','custom');
panel().querySelector('p input').value='我的规则';panel().querySelector('p button').click();await s('save').onclick();assert(saved.BackupRoutes['我的规则'].length===1&&!saved.BackupRoutes['自定义']&&saved.Domains['我的规则']&&!saved.Domains['自定义'],'rename');
panel().querySelectorAll('p button')[1].click();await s('save').onclick();assert(!saved.Domains['我的规则']&&!saved.BackupRoutes['我的规则'],'delete');
tab('X').click();seed.Nodes[0].Weight++;await poll();assert(s('save').disabled,'stale');seed.Nodes[0].Weight--;await poll();
text().value=text().value.replace('\nexample.test','');await s('save').onclick();assert(okLayout&&!s('save').disabled,'reload');
window.scrollTo(0,0);document.body.setAttribute('data-test','ok')
},120)
</script></body></html>"""
print(h)
