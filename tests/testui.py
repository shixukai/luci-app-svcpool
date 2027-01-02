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
    "Affinity": {"Gemini": "Google A", "Antigravity": "Google A"},
    "Minutes": 12,
    "Triggers": {"Gemini": ["gemini.test"]},
    "Related": {"Gemini": ["shared.test"]},
    "DirectLinks": {"main.test": ["shared.test"]},
    "Interval": 240,
    "Exclude": {},
    "PausedRoutes": {"Antigravity": ["fake-main-4"]},
    "SelectedRoutes": {
        "X": [n["Route"] for n in nodes if not n["Backup"]],
        "Claude": ["missing-main"],
        "GitHub": ["fake-main-2", "missing-main"],
    },
    "BackupRoutes": {"Claude": ["fake-spare-1"], "GitHub": ["missing-spare"], "Antigravity": ["fake-spare-3"]},
}
# Distinct weights on two slots sharing one route in each role.
nodes.append({**nodes[4], "Name": "Demo6", "Weight": 11})
nodes.append({**nodes[6], "Name": "Spare4", "Weight": 17})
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
for node in (n for n in nodes if n["Backup"]):
    checks["X/" + node["Name"]] = {
        "Phase": "online", "Up": True, "Active": 2, "Count": 58, "Bytes": 2 * 1024**2,
    }
s = {
    "Config": config, "Nodes": nodes, "Checks": checks, "Log": [],
    "LinkHits": 7, "LinkConflicts": 3, "Pins": 13, "Restored": 7, "Snapshot": "ready",
    "HealthSource": "live", "Protection": "inherit",
    "HAStatus": {
        "Demo1": "UP", "Demo2": "DOWN", "Demo3": "UP", "Demo4": "MAINT",
        "Demo5": "DRAIN", "Demo6": "UP", "Spare1": "NOLB", "Spare2": "UNKNOWN", "Spare3": "UP", "Spare4": "UP",
    },
    "Eligible": {"X": ["Demo1", "Demo3"], "Claude": {}},
    "LastRoute": {"X": {"Name": "Demo2", "At": 1800000000}},
    "Shared": {
        "Demo5": ["Spare2", "Demo6", "Spare4"], "Demo6": ["Demo5", "Spare2", "Spare4"],
        "Spare2": ["Demo5", "Demo6", "Spare4"], "Spare4": ["Demo5", "Demo6", "Spare2"],
    },
    "Audit": {
        "X": [
            {"Domain": "x.test", "DNS": "proxy", "IPv6": "partial", "Conflict": "fixed"},
            {"Domain": "*.x.test", "DNS": "missing", "IPv6": "missing", "Conflict": ""},
        ],
        "Claude": {},
    },
}

h="""<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{font:15px system-ui;margin:32px} td,th{padding:10px;text-align:left} td{border-bottom:1px solid #ddd} table{width:100%} summary{padding:8px} details{padding:4px} label{margin-right:16px} button{padding:8px} </style>
<script>
const seed="""+json.dumps(s)+""";seed.Last=Date.now()/1000;
let verPending=false,restoreValid=false;
let saved,checks=0,reads=0,okLayout=false;let accepted=false,confirms=0,saves=0;
let warning='',mode='active',previewError='',previews=[];
window.confirm=m=>{warning=m;if(m.includes('确认保存')){confirms++;return accepted}return true};
window.setInterval=fn=>window.poll=fn;
window.fetch=async (url,opts)=>{
 if(url.endsWith('state')){
   reads++;const state=JSON.parse(JSON.stringify({direct:{v4:{site:'11',tcp:'2',udp:'3'},v6:{site:'7',tcp:'5',udp:'0'}},pending:verPending,rollback:'',data:seed,mode,saved:JSON.stringify(seed.Config)}));
   for(const key of ['SelectedRoutes','BackupRoutes'])
    for(const [k,v] of Object.entries(state.data.Config[key]))if(!v.length)state.data.Config[key][k]={};
   return {json:async()=>state}
 }
 if(!url.endsWith('submit')||opts.method!=='POST'||!opts.body.has('token'))throw Error('request');
 if(opts.body.get('op')==='versions')return {ok:true,json:async()=>({pending:verPending,versions:[{id:'1000000000000000000',at:1800000000,changes:[{field:'流量套餐',before:0,after:1,changed:1},{field:'保护',before:false,after:true,changed:0}]}]})};
 if(opts.body.get('op')==='restore'){
  restoreValid=opts.body.get('schema')==='6'&&opts.body.get('id')==='1000000000000000000'&&opts.body.get('base')===JSON.stringify(seed.Config)&&opts.body.get('layout')===seed.Nodes.map(n=>n.Name+'='+n.Route+'='+n.Weight).join(',');
  return {ok:false,text:async()=>'节点变化，请刷新'}
 }
 if(opts.body.get('op')==='preview'){
  const domains=JSON.parse(opts.body.get('domains'));previews.push(domains);
  if(previewError)return {ok:false,json:async()=>({error:previewError})};
  return {ok:true,json:async()=>({results:domains.map(Domain=>({
   Domain,DNS:Domain==='uncovered.test'?'missing':'proxy',
   IPv6:Domain==='partial.test'?'partial':'exact',Conflict:Domain==='fixed.test'?'fixed':''
  }))})}
 }
 if(opts.body.get('op')==='check')checks++;
 else {
  saves++;okLayout=opts.body.get("schema")==="6"&&opts.body.get('layout')===seed.Nodes.map(n=>n.Name+'='+n.Route+'='+n.Weight).join(',')&&opts.body.get('base')===JSON.stringify(seed.Config);
  seed.Config=saved=JSON.parse(opts.body.get('config'));
  seed.Protection=saved.ProtectDefault?'active':'inherit'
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
const spares=()=>panel().querySelectorAll('.reserve input[type=checkbox]');
const text=()=>panel().querySelector('textarea');
const affinity=()=>panel().querySelector('input[aria-label$="会话组"]');
const group=value=>{affinity().value=value;affinity().dispatchEvent(new Event('input',{bubbles:true}))};
const pages=['overview','rules','monitor','nodes','budget','versions'];
const nav=page=>s('nav').querySelector('button[data-page="'+page+'"]');
const shown=el=>!!el?.getClientRects().length;
function checkPage(page){
 const active=[...document.querySelectorAll('[data-panel]')].filter(el=>!el.hidden);
 assert(active.length===1&&active[0].dataset.panel===page&&shown(active[0]),'panel'+page);
 assert(shown(s('actions'))===['rules','budget'].includes(page),'actions'+page);
 assert(document.documentElement.scrollWidth<=document.documentElement.clientWidth+1,'overflow'+page)
}
function go(page){
 assert(shown(nav(page))&&!nav(page).disabled,'nav'+page);
 nav(page).click();checkPage(page)
}
assert(!s('save').disabled,'disabled');
assert(s('nav').querySelectorAll('button[data-page]').length===pages.length&&pages.every(nav),'navigation');
checkPage('overview');
const summaryButton=name=>s('summary').querySelector('button[data-service="'+name+'"]');
assert(Object.keys(seed.Config.Domains).every(name=>shown(summaryButton(name))),'summaryservices');
summaryButton('Gemini').click();checkPage('rules');
assert(tab('Gemini').getAttribute('aria-pressed')==='true'&&text().value==='gemini.test','summaryedit');
text().value+='\ndraft.test';text().dispatchEvent(new Event('input',{bubbles:true}));
go('nodes');await poll();checkPage('nodes');go('overview');go('rules');
assert(text().value==='gemini.test\ndraft.test'&&saves===0,'ruledraft');
text().value='gemini.test';text().dispatchEvent(new Event('input',{bubbles:true}));
tab('X').click();
assert(s('info').textContent.includes('保持中的会话 13')&&s('info').textContent.includes('本次启动恢复 7 条绑定')&&s('info').textContent.includes('快照已写入'),'recovery');
assert(!affinity().value,'independent');
const inputs=()=>panel().querySelectorAll('.links textarea');
assert(s('directStats').textContent.includes('IPv4 · 主站 11 · 辅助 TCP 2 · 辅助 UDP 3')&&s('directStats').textContent.includes('IPv6 · 主站 7 · 辅助 TCP 5 · 辅助 UDP 0'),'directstats');
assert(s('info').textContent.includes('关联命中 7 · 关联冲突 3')&&s('link').value==='60'&&s('direct').value==='main.test shared.test','linkinit');
tab('Gemini').click();assert(affinity().value==='Google A','groupinit');
assert(inputs()[0].value==='gemini.test'&&inputs()[1].value==='shared.test','linkload');
const cell=(service,index)=>[...s('matrix').rows].find(r=>r.cells[0].firstChild.textContent===service).cells[index];
const choice=index=>boxes()[index-1].parentElement.textContent;
assert(!choice(1).includes('Google 地区')&&!cell('Antigravity',1).textContent.includes('Google 地区'),'legacyregion');
seed.Regions={
 Demo1:{Country:'Example A',Status:'blocked',Bad:2,Good:0,At:1800000000,Next:1800000300},
 Demo2:{Country:'Example B',Status:'recovering',Good:2},
 Demo3:{Country:'Example C',Status:'ok'},
 Demo4:{Country:'Example D',Status:'retry',Bad:1},
 Demo5:{Status:'unknown',At:1800000000},
 Demo6:{Status:'unknown'},
 Spare1:{Country:'Unused',Status:'ok'}
};
seed.Checks['Antigravity/Demo2']={Phase:'offline',Up:false,Result:'连接超时'};
await poll();
assert(choice(1).includes('Example A')&&choice(1).includes('暂停分配')&&!choice(1).includes('探测通过'),'linkedregion');
assert(cell('Gemini',1).textContent.includes('暂停分配')&&!cell('X',1).textContent.includes('Google 地区'),'regionscope');
assert(choice(4).includes('地区')&&choice(4).includes('复检')&&!choice(4).includes('支持'),'regionretry');
tab('Antigravity').click();
assert(choice(2).includes('HAProxy DOWN')&&choice(2).includes('恢复 2/3')&&choice(2).includes('暂停分配'),'regionha');
const recover=cell('Antigravity',2).textContent;
assert(recover.includes('恢复 2/3')&&recover.includes('暂停分配')&&recover.includes('连接超时'),'regionreason');
assert(spares()[2].checked&&!choice(9).includes('Google 地区')&&!cell('Antigravity',8).textContent.includes('Google 地区'),'regionspare');
assert(!choice(4).includes('Google 地区')&&!cell('Antigravity',4).textContent.includes('Google 地区'),'regioninactive');
spares()[2].click();
assert(choice(3).includes('Example C')&&choice(3).includes('公开支持名单'),'regionok');
assert(choice(5).includes('地区未知')&&choice(6).includes('地区待检测')&&!choice(5).includes('探测通过'),'regionunknown');
assert(!choice(6).includes('支持')&&!choice(7).includes('Unused')&&!cell('Antigravity',6).textContent.includes('Unused'),'regionunselected');
seed.Regions.Demo1.Country='';await poll();
assert(choice(1).includes('地区未知 · 继续暂停')&&!choice(1).includes('不支持')&&cell('Gemini',1).textContent.includes('地区未知 · 继续暂停'),'regionstillblocked');
delete seed.Regions.Demo3;
seed.Regions.Demo1={Country:'Example Z',Status:'ok'};await poll();
assert(choice(3).includes('地区待检测')&&!choice(3).includes('Example C'),'regionpending');
assert(choice(1).includes('Example Z')&&!choice(1).includes('暂停分配'),'regionrefresh');
tab('X').click();
seed.Snapshot='pending';await poll();assert(s('info').textContent.includes('快照待写入'),'pending');
seed.Snapshot='error';await poll();assert(s('info').textContent.includes('快照写入失败'),'snapshoterror');
seed.Snapshot='ready';
assert([...s('matrix').rows].find(r=>r.cells[0].textContent==='HTTPS').cells[7].textContent==='未探测','diagnostic');
const xrow=()=>[...s('matrix').rows].find(r=>r.firstChild.textContent.startsWith('X'));
assert(boxes().length===10&&[...spares()].every(x=>!x.checked),'defaults');
assert(panel().textContent.includes('与 Demo5、Demo6、Spare4 共用')&&xrow().cells[6].textContent.includes('不探测'),'off');
assert(text().value.includes('*.x.test'),'x');
const [mainA,mainB]=[boxes()[4],boxes()[5]],[spareA,spareB]=[spares()[1],spares()[3]];
mainA.click();assert(!mainB.checked&&!spareA.checked&&!spareB.checked,'mainlinked');
spareB.click();await poll();assert(spareA.checked&&!mainA.checked&&!mainB.checked,'sparelinked');
spareA.click();mainB.click();assert(mainA.checked&&mainB.checked&&!spareA.checked&&!spareB.checked,'reverselink');
assert([mainA,mainB,spareA,spareB].every(b=>b.parentElement.textContent.includes('联动')),'linkedlabel');
assert(mainB.parentElement.textContent.includes('权重 11')&&spareB.parentElement.textContent.includes('权重 17'),'linkedweights');
const route=()=>panel().querySelector('.route').textContent;
const check=()=>[...panel().querySelectorAll('button')].find(b=>b.textContent==='检查域名').onclick();
const edit=domain=>{text().value+='\n'+domain;text().dispatchEvent(new Event('input',{bubbles:true}))};
assert(!s('protect').checked&&s('protection').textContent.includes('继承'),'inherit');
assert(s('info').textContent.includes('实时')&&panel().textContent.includes('HAProxy DOWN')&&s('matrix').textContent.includes('HAProxy MAINT'),'health');
assert(panel().textContent.includes('与 Spare2、Demo6、Spare4 共用')&&route().includes('当前可分配 · Demo1、Demo3')&&route().includes('最近一次新连接 · Demo2'),'routes');
assert(xrow().textContent.includes('Demo1、Demo3')&&xrow().textContent.includes('最近一次新连接 · Demo2')&&xrow().textContent.includes('2 个域名有提示'),'matrix');
const summary=()=>panel().querySelector('summary').textContent;
assert(summary().includes('固定出口')&&summary().includes('DNS 未覆盖')&&summary().includes('IPv6 部分覆盖'),'audit');
tab('Claude').click();assert(route().includes('暂无可用节点')&&route().includes('暂无记录')&&panel().querySelector('details').hidden,'emptyruntime');
tab('X').click();seed.HealthSource='stale';seed.Protection='pending';await poll();
assert(s('info').textContent.includes('已过期')&&panel().textContent.includes('UP（过期）')&&s('protection').textContent.includes('等待'),'old');
seed.HealthSource='mismatch';seed.Protection='error';mode='offline';await poll();
assert(s('info').textContent.includes('不匹配')&&route().includes('原路由')&&!route().includes('Demo1、Demo3')&&s('protection').textContent.includes('异常'),'mismatch');
mode='uncertain';await poll();
assert(s('info').textContent.includes('正在复核')&&route().includes('待确认'),'uncertain');
for(const [status,expected] of [['ipv4-only','IPv6 转发异常'],['ipv6-only','IPv4 转发异常']]){
 mode=status;await poll();
 assert(s('info').textContent.includes(expected)&&s('info').classList.contains('caution')&&route().includes('Demo1、Demo3'),'partialstack');
}
seed.HealthSource='live';seed.Protection='inherit';mode='active';await poll();
assert(!s('info').classList.contains('caution'),'stackrestored');
assert(!s('matrix').textContent.includes(seed.Nodes[3].Route),'privacy');
await s('save').onclick();assert(confirms===1&&!saved&&tab('Claude').getAttribute('aria-pressed')==='true','lostprimary');
assert(warning.includes('仅使用备用')&&warning.includes('Claude · 缺失主节点 1 个，备用节点 0 个'),'combined');
boxes()[0].click();spares()[0].click();confirms=0;
await s('save').onclick();assert(!saved&&confirms===1&&!warning.includes('仅使用备用')&&warning.includes('GitHub · 缺失主节点 1 个，备用节点 1 个'),'partial');
assert(warning.includes('Claude · 缺失主节点 1 个')&&!warning.includes(seed.Nodes[1].Route),'labels');
accepted=true;confirms=0;
go('nodes');
const row=[...s('matrix').rows].find(r=>r.firstChild.textContent.startsWith('Antigravity'));
row.querySelector('button').click();checkPage('rules');
assert(!boxes()[3].checked,'legacy');
boxes()[3].click();
tab('X').click();
boxes().forEach(b=>b.checked=false);await s('save').onclick();assert(!saved,'empty');
boxes()[0].click();boxes()[2].click();text().value+='\nexample.test';await poll();assert(text().value.includes('example.test')&&!boxes()[3].checked,'draft');
s('test').click();assert(checks===1,'probe');
assert(!previews.length,'unchanged');
const before=reads;await s('save').onclick();
assert(previews.length===1&&previews[0].join(',')==='x.test,*.x.test,example.test','preflight');
assert(confirms===1&&saved.SelectedRoutes.GitHub.length===1&&saved.SelectedRoutes.GitHub[0]===seed.Nodes[1].Route&&saved.BackupRoutes.GitHub.length===0,'removed');
accepted=false;confirms=0;
assert(okLayout&&reads>before&&s('msg').textContent.includes('回读'),'readback');
assert(saved.SelectedRoutes.X.length===2&&saved.SelectedRoutes.Antigravity.length===5&&saved.PausedRoutes.Antigravity.length===1,'selected');
assert(Object.keys(saved.Domains).every(k=>Array.isArray(saved.BackupRoutes[k])&&!saved.BackupRoutes[k].length),'blank');
spares()[0].click();spares()[1].click();await poll();assert(panel().textContent.includes('主备模式'),'mixed');
await s('save').onclick();assert(confirms===0&&saved.SelectedRoutes.X.length===2&&saved.BackupRoutes.X.length===2&&xrow().cells[6].textContent.includes('探测通过'),'mixedsave');
assert(saved.SelectedRoutes.Antigravity.filter(id=>id===seed.Nodes[4].Route).length===1&&
 saved.BackupRoutes.X.filter(id=>id===seed.Nodes[6].Route).length===1&&spareA.checked&&spareB.checked&&okLayout,'dedup');
const routes=()=>JSON.stringify([saved.SelectedRoutes,saved.BackupRoutes]);
const originalRoutes=routes(),beforeGroup=saves;
assert(saved.Affinity.Antigravity==='Google A'&&saved.Affinity.Gemini==='Google A'&&!saved.Affinity.X,'groupspreserved');
tab('Antigravity').click();
for(const invalid of ['-A','Google A ','Google/Api','组'.repeat(33)]){
 group(invalid);tab('X').click();await s('save').onclick();
 assert(saves===beforeGroup&&document.activeElement===affinity()&&affinity().value===invalid&&s('msg').textContent.includes('会话组'),'groupinvalid')
}
group('关联 A_1.2-组');await poll();assert(affinity().value==='关联 A_1.2-组'&&s('msg').textContent.includes('尚未保存'),'groupdraft');
tab('Gemini').click();group('关联 A_1.2-组');await s('save').onclick();
assert(saved.Affinity.Gemini==='关联 A_1.2-组'&&saved.Affinity.Antigravity===saved.Affinity.Gemini&&routes()===originalRoutes&&okLayout,'groupsave');
group('');tab('Antigravity').click();group('');await s('save').onclick();
assert(JSON.stringify(saved.Affinity)==='{}'&&routes()===originalRoutes&&okLayout,'groupclear');
assert(!saved.Regions&&cell('Antigravity',1).textContent.includes('Example Z')&&!cell('Gemini',1).textContent.includes('Example Z'),'regionungroup');
delete seed.Regions;await poll();
assert(!choice(1).includes('Example Z')&&choice(1).includes('探测通过'),'regionremoved');
tab('X').click();
assert(saved.Triggers.Gemini[0]==='gemini.test'&&saved.Related.Gemini[0]==='shared.test'&&saved.DirectLinks['main.test'][0]==='shared.test'&&saved.LinkSeconds===60,'linkpreserve');
const beforeLinks=saves,linkEdit=(t,r)=>{inputs()[0].value=t;inputs()[1].value=r};
for(const [t,r] of [['x.test',''],['','shared.test'],['*.x.test','shared.test'],['gemini.test','shared.test'],['x.test','gitHub.test'],['x.test','other.x.test'],['x.test','github.test'],['x.test','main.test'],['x.test','shared.test shared.test'],['x.test',Array.from({length:33},(_,i)=>i+'.test').join(' ')]]){
 linkEdit(t,r);await s('save').onclick();assert(saves===beforeLinks,'linkinvalid')
}
linkEdit('api.x.test','shared.test');
for(const value of ['foo.test','foo.test api.x.test','x.test shared.test','main.test shared.test\nmain.test other.test','foo.test bar.test\nbar.test shared.test','foo.test '+Array.from({length:9},(_,i)=>i+'.test').join(' ')]){
 s('direct').value=value;await s('save').onclick();assert(saves===beforeLinks,'directinvalid')
}
s('direct').value='main.test shared.test\nother.test shared.test aux.test';
for(const value of ['9','300.1','301','']){
 s('link').value=value;await s('save').onclick();assert(saves===beforeLinks,'linktime')
}
s('link').value='300';await poll();await s('save').onclick();
assert(saved.LinkSeconds===300&&saved.Triggers.X[0]==='api.x.test'&&saved.Related.X[0]==='shared.test'&&saved.DirectLinks['other.test'].join(' ')==='shared.test aux.test'&&okLayout&&routes()===originalRoutes&&s('msg').textContent.includes('回读'),'linksave');
linkEdit('','');s('direct').value='';s('link').value='10';await s('save').onclick();
assert(!saved.Triggers.X&&!saved.Related.X&&!Object.keys(saved.DirectLinks).length&&saved.LinkSeconds===10&&saved.Related.Gemini.length===1,'linkclear');
const beforeProtection=saves;
s('protect').click();await poll();await s('save').onclick();
assert(s('protect').checked&&!saved.ProtectDefault&&saves===beforeProtection&&warning.includes('开启')&&warning.includes('1181')&&warning.includes('暂停'),'protectcancel');
accepted=true;await s('save').onclick();
assert(saved.ProtectDefault&&s('protection').textContent.includes('已生效')&&routes()===originalRoutes&&okLayout,'protect');
s('protect').click();await s('save').onclick();
assert(warning.includes('关闭')&&warning.includes('继承')&&!saved.ProtectDefault&&routes()===originalRoutes,'unprotect');
accepted=false;confirms=0;
spares()[0].click();await s('save').onclick();
const history=xrow().cells[6].textContent;
assert(history.includes('不探测')&&history.includes('既有连接 2 / 累计 58')&&history.includes('累计流量 2.0 MiB')&&!history.includes('探测通过'),'history');
spares()[0].click();
boxes()[0].click();boxes()[2].click();assert(panel().textContent.includes('持续消耗备用额度'),'warning');
const prior=saves;await s('save').onclick();assert(confirms===1&&saves===prior&&saved.SelectedRoutes.X.length===2,'cancel');
accepted=true;await s('save').onclick();assert(confirms===2&&!saved.SelectedRoutes.X.length&&saved.BackupRoutes.X.length===2,'direct');
await poll();assert(xrow().cells[1].textContent.includes('未选用'),'emptyobject');await s('save').onclick();assert(confirms===2,'repeat');
boxes()[0].click();boxes()[2].click();await s('save').onclick();assert(confirms===2&&saved.SelectedRoutes.X.length===2,'restored');
s('name').value='DNS';s('new').click();assert(!tab('DNS'),'reserved');
s('name').value='自定义';s('new').click();assert([...spares()].every(b=>!b.checked),'newdefault');
assert(!affinity().value,'newgroup');group('自定义组');spares()[2].click();text().value='*.custom.test';linkEdit('app.custom.test','shared.test');await s('save').onclick();assert(saved.Related['自定义'][0]==='shared.test'&&saved.Triggers['自定义'][0]==='app.custom.test'&&saved.Affinity['自定义']==='自定义组'&&saved.Domains['自定义'][0]==='*.custom.test','custom');
panel().querySelector('p input').value='我的规则';panel().querySelector('p button').click();await s('save').onclick();assert(saved.Related['我的规则'][0]==='shared.test'&&saved.Triggers['我的规则'][0]==='app.custom.test'&&!saved.Triggers['自定义']&&!saved.Related['自定义']&&saved.Affinity['我的规则']==='自定义组'&&!saved.Affinity['自定义']&&saved.BackupRoutes['我的规则'].length===1&&!saved.BackupRoutes['自定义']&&saved.Domains['我的规则']&&!saved.Domains['自定义'],'rename');
panel().querySelectorAll('p button')[1].click();await s('save').onclick();assert(!saved.Related['我的规则']&&!saved.Triggers['我的规则']&&!saved.Affinity['我的规则']&&!saved.Domains['我的规则']&&!saved.BackupRoutes['我的规则'],'delete');
tab('X').click();seed.Nodes[0].Weight++;await poll();assert(s('save').disabled,'stale');seed.Nodes[0].Weight--;await poll();
text().value=text().value.replace('\nexample.test','');await s('save').onclick();assert(okLayout&&!s('save').disabled,'reload');
accepted=false;confirms=0;previews=[];
const beforeAudit=saves;
edit('partial.test');await check();await poll();
assert(panel().querySelector('details').open&&summary().includes('IPv6 部分覆盖')&&previews[0].includes('partial.test')&&saves===beforeAudit,'manual');
await s('save').onclick();
assert(confirms===0&&saves===beforeAudit+1&&saved.Domains.X.includes('partial.test')&&previews.length===2,'ipvonly');
assert(summary().includes('域名预检')&&!summary().includes('固定出口'),'oldaudit');
seed.Audit.X=saved.Domains.X.map(Domain=>({Domain,DNS:'gfw',IPv6:'exact',Conflict:''}));await poll();
assert(summary().includes('当前规则')&&!summary().includes('IPv6 部分覆盖'),'newaudit');
group('X会话');edit('fixed.test');previewError='请核对 <b>域名</b>';await check();
assert(panel().textContent.includes(previewError)&&!panel().querySelector('b'),'safemessage');
await s('save').onclick();
assert(!saved.Affinity.X&&affinity().value==='X会话'&&saves===beforeAudit+1&&s('msg').textContent.includes('未保存')&&text().value.includes('fixed.test')&&!s('save').disabled,'previewfail');
previewError='';previews=[];
tab('GitHub').click();edit('uncovered.test');await s('save').onclick();
assert(previews.length===2&&confirms===1&&warning.includes('GitHub')&&warning.includes('uncovered.test · DNS 未覆盖')&&warning.includes('fixed.test · 命中固定出口')&&!warning.includes('IPv6'),'merged');
await poll();assert(text().value.includes('uncovered.test')&&summary().includes('DNS 未覆盖')&&saves===beforeAudit+1,'cancelpreview');
tab('X').click();assert(text().value.includes('fixed.test')&&summary().includes('固定出口'),'persistpreview');
accepted=true;await s('save').onclick();
assert(saved.Affinity.X==='X会话'&&saved.Domains.X.includes('fixed.test')&&saved.Domains.GitHub.includes('uncovered.test')&&okLayout,'confirmrisk');
assert(Array.isArray(saved.Budgets)&&saved.Budgets.length===0,'budget-default');
go('budget');s('budgetPanel').open=true;s('addBudget').click();
const plan=s('budgets').firstElementChild;
const [planName,limit,initial,day,warn]=plan.querySelectorAll('input:not([type=checkbox])');
const peers=plan.querySelectorAll('input[type=checkbox]');
assert(peers.length===9&&!peers[8].checked&&plan.textContent.includes('Demo5、Demo6'),'budget-peers');
planName.value='共享 A';limit.value='100';initial.value='9';day.value='29';warn.value='75';peers[0].click();peers[4].click();
const preBudget=saves;
go('rules');await poll();go('budget');
assert(shown(planName)&&planName.value==='共享 A'&&limit.value==='100'&&day.value==='29'&&peers[4].checked&&saves===preBudget,'budgetdraft');
await s('save').onclick();assert(saves===preBudget,'budget-day');
day.value='28';peers[8].click();await poll();accepted=false;await s('save').onclick();
assert(saves===preBudget&&warning.includes('流量保护')&&limit.value==='100','budget-cancel');
accepted=true;await s('save').onclick();
const planSaved=saved.Budgets[0];
assert(okLayout&&planSaved.Protect&&planSaved.Day===28&&planSaved.UsedMiB===9&&planSaved.Warn===75&&planSaved.LimitMiB===100&&planSaved.Name==='共享 A'&&planSaved.Routes.join(',')==='fake-main-1,fake-main-5','budget-save');
s('addBudget').click();
const extra=s('budgets').lastElementChild;
extra.querySelector('input').value='共享 B';extra.querySelector('input[type=number]').value='900';extra.querySelector('input[type=checkbox]').click();
await s('save').onclick();assert(saves===preBudget+1&&s('msg').textContent.includes('只能计入'),'budget-conflict');
extra.querySelector('button').click();
seed.Usage=[{Name:'共享 A',MiB:103.4,Percent:103.4,Warning:true,Blocked:true,Reset:1800000000}];
seed.MeterError=true;seed.RouteMiB={Demo1:17};
seed.Telemetry={Since:1800000000,Dropped:4,Insights:['网络超时增加'],Windows:{'24h':{Services:{X:{Probes:4,Passed:3,TLSms:150,TLSCount:2,Reasons:{network:1}}}},'7d':{Interfaces:{test0:{RxDrops:21}},Nodes:{Demo1:{Dials:5}}}},Trend:[{At:1800000000,Timeouts:7}],Changes:[{At:1800000001,Service:'X',From:'Demo1',To:'Spare1',Reason:'backup'}]};
await poll();
assert(s('usage').textContent.includes('计量文件异常')&&s('usage').textContent.includes('暂停分配')&&s('usage').textContent.includes('103.4%')&&s('matrix').textContent.includes('17.0 MiB'),'budget-usage');
checkPage('budget');go('monitor');
assert(s('healthSummary').textContent.includes('丢失 4 条采样')&&s('insights').textContent.includes('网络超时增加'),'insights');
assert(s('stats').textContent.includes('75.0%')&&s('stats').textContent.includes('75 ms')&&s('stats').textContent.includes('网络 1')&&s('changes').textContent.includes('切换备用')&&s('trend').textContent.includes('7'),'monitor');
s('window').value='7d';s('group').value='Nodes';s('group').onchange();
assert(s('stats').textContent.includes('0.0%（0/5）'),'monitor-zero');
s('group').value='Interfaces';await poll();assert(s('stats').textContent.includes('test0')&&s('stats').textContent.includes('21'),'monitor-window');
checkPage('monitor');go('budget');
plan.querySelector('button').click();await s('save').onclick();assert(!saved.Budgets.length,'budget-delete');
go('versions');await s('reloadVersions').onclick();checkPage('versions');
assert(s('versionList').textContent.includes('流量套餐 · 0 → 1')&&s('versionList').textContent.includes('关闭 → 开启'),'version-preview');
const restore=s('versionList').querySelector('button');
verPending=true;await poll();assert(restore.disabled&&s('save').disabled&&!s('verification').hidden,'pending');
verPending=false;await poll();assert(!restore.disabled&&!s('save').disabled,'verified');
await restore.onclick();
assert(restoreValid&&s('versionMsg').textContent.includes('节点变化')&&!s('save').disabled,'restore-rejected');
go('overview');window.scrollTo(0,0);document.body.setAttribute('data-test','ok')
},120)
</script></body></html>"""
print(h)
