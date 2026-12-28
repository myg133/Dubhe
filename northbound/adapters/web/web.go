package web

import (
	"net/http"
)

const testPageHTML = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<title>天枢 · Dubhe Hub Test Page</title>
<style>
body{font-family:system-ui,sans-serif;margin:24px;max-width:960px}
textarea,input,button{font:inherit;margin:4px 0;padding:6px}
pre{background:#f4f4f4;padding:12px;min-height:160px;white-space:pre-wrap}
.row{display:flex;gap:8px}
.row>*{flex:1}
</style>
</head>
<body>
<h1>天枢 · Dubhe Hub 测试页（hub.v1）</h1>
<div class="row">
<input id="base" placeholder="hub base url" value="">
<input id="token" placeholder="IdP access token">
</div>
<div class="row">
<input id="text" placeholder="intent text" value="">
<input id="skill" placeholder="skill_id (task_hint)" value="">
</div>
<button id="connect">连接 WSS 并发送意图</button>
<button id="pull">拉取通知</button>
<pre id="log"></pre>
<script>
let ws=null,seq=0,session="";
const log=(m)=>{const el=document.getElementById("log");el.textContent+=m+"\n"};
const send=(type,payload)=>{const env={v:"hub.v1",id:"web-"+Math.random().toString(36).slice(2),type:type,ts_ms:Date.now(),session_id:session,payload:payload};ws.send(JSON.stringify(env));log(">> "+type)};
document.getElementById("connect").onclick=()=>{
  const base=document.getElementById("base").value.replace(/\/$/,"");
  const token=document.getElementById("token").value;
  const url=base.replace(/^http/,"ws")+"/hub/v1/ws";
  ws=new WebSocket(url);
  ws.onopen=()=>{
    send("client.hello",{client_id:"web-test",client_type:"web",idp_token:token,capabilities:{streaming:true,approval_ui:true,rich_media:false,push:true,async:true,max_message_bytes:65536},locale:"zh"});
  };
  ws.onmessage=(ev)=>{
    const env=JSON.parse(ev.data);
    if(env.type==="server.welcome") session=env.payload.session_id;
    log("<< "+env.type+" "+JSON.stringify(env.payload||{}).slice(0,240));
    if(env.type==="task.accepted"){
      const text=document.getElementById("text").value;
      send("subscription.set",{topics:["tasks","approvals"],filters:{}});
    }
    if(env.type==="approval.request"){
      log("approval ticket bound; use approval.decision with args_digest");
    }
  };
  ws.onerror=()=>log("ws error");
};
document.getElementById("pull").onclick=()=>{
  if(!ws)return;
  send("subscription.pull",{since_seq:seq});
};
</script>
</body>
</html>`

func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self' ws: wss:")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(testPageHTML))
	})
}
