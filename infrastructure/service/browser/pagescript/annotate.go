// Annotation programs: the hit-test descriptor, the element and page
// info extractors, the badge painters and remover the chromedp session
// evaluates, plus the in-page pick listener the desktop-native annotate
// mode arms. The chromedp adapter and the native bridge path run the
// same texts, so a mark means the same thing on both backends.
package pagescript

import (
	"encoding/json"
	"strconv"
)

// AnnotateDescriptor runs with this bound to the picked element. Per level
// the selector is tag#id, else tag.cls.cls (two sane classes at most), else
// tag:nth-of-type; four ancestors at most, shadow boundaries joined with
// " >>> ". The rect is in top-viewport CSS pixels, frame offsets included.
const AnnotateDescriptor = `function(){
const e=this;
if(!e||e.nodeType!==1)return{missed:true};
const cssv=s=>String(s).replace(/([^\w-])/g,'\\$1');
const seg=el=>{
	const tag=el.tagName.toLowerCase();
	if(el.id)return tag+'#'+cssv(el.id);
	const cls=[...el.classList].filter(c=>/^[A-Za-z_][\w-]*$/.test(c)).slice(0,2);
	if(cls.length)return tag+'.'+cls.map(cssv).join('.');
	const p=el.parentElement;
	if(p){const same=[...p.children].filter(c=>c.tagName===el.tagName);
		if(same.length>1)return tag+':nth-of-type('+(same.indexOf(el)+1)+')';}
	return tag;
};
const nth=el=>{
	const tag=el.tagName.toLowerCase();const p=el.parentElement;
	if(!p)return tag;
	const same=[...p.children].filter(c=>c.tagName===el.tagName);
	return same.length>1?tag+':nth-of-type('+(same.indexOf(el)+1)+')':tag;
};
let chains=[[]],node=e,d=0;
while(node&&node.nodeType===1&&d<4){
	chains[0].unshift(seg(node));d++;
	const root=node.getRootNode();
	if(root&&root.host){node=root.host;chains.unshift([]);continue;}
	node=node.parentElement;
}
const selector=chains.map(c=>c.join(' > ')).join(' >>> ');
let pchains=[[]],pn=e,pd=0;
while(pn&&pn.nodeType===1&&pd<24){
	pchains[0].unshift(nth(pn));pd++;
	const root=pn.getRootNode();
	if(root&&root.host){pn=root.host;pchains.unshift([]);continue;}
	pn=pn.parentElement;
}
const elementPath=pchains.map(c=>c.join(' > ')).join(' >>> ');
const framePath=[];let offX=0,offY=0;
// Accumulate frameElement rects so rect is top-viewport CSS px like the
// client's click point — the pin marker is painted in the main document.
try{let w=window;while(w.frameElement){const fr=w.frameElement.getBoundingClientRect();
	offX+=fr.left;offY+=fr.top;framePath.unshift(seg(w.frameElement));w=w.parent;}}catch(_){}
const roleMap={BUTTON:'button',SELECT:'combobox',TEXTAREA:'textbox',NAV:'navigation',MAIN:'main',
	ASIDE:'complementary',H1:'heading',H2:'heading',H3:'heading',H4:'heading',H5:'heading',
	H6:'heading',UL:'list',OL:'list',LI:'listitem',TABLE:'table',IMG:'img',DIALOG:'dialog',FORM:'form'};
let role=e.getAttribute('role')||'';
if(!role){
	if(e.tagName==='INPUT'){const t=(e.getAttribute('type')||'text').toLowerCase();
		role={checkbox:'checkbox',radio:'radio',range:'slider',number:'spinbutton',
			search:'searchbox',submit:'button',button:'button',reset:'button',image:'button'}[t]||'textbox';}
	else if(e.tagName==='A'){role=e.hasAttribute('href')?'link':'';}
	else role=roleMap[e.tagName]||'';
}
let name='';
const aria=e.getAttribute('aria-label');if(aria)name=aria.trim();
if(!name){const lb=e.getAttribute('aria-labelledby');
	if(lb){name=lb.split(/\s+/).map(id=>{const n=e.ownerDocument.getElementById(id);return n?n.textContent:''}).join(' ').trim();}}
if(!name){const al=e.getAttribute('alt')||e.getAttribute('title')||e.getAttribute('placeholder');if(al)name=al.trim();}
if(!name&&(e.tagName==='A'||e.tagName==='BUTTON'||role==='button'||role==='link'))name=(e.textContent||'').trim();
if(!name){try{const lab=e.labels&&e.labels[0];if(lab)name=(lab.textContent||'').trim();}catch(_){}}
let immediate=[...e.childNodes].filter(n=>n.nodeType===3).map(n=>n.textContent).join('').trim();
if(!immediate)immediate=(e.innerText||'').trim();
immediate=immediate.replace(/\s+/g,' ').slice(0,200);
let nearby='';
try{const p=e.parentElement;
	if(p){let t=(p.innerText||'').trim();
		const et=(e.innerText||'').trim();
		if(et&&t.includes(et))t=t.replace(et,'');
		nearby=t.replace(/\s+/g,' ').trim().slice(0,300);}}catch(_){}
let fixed=false;
for(let n=e;n&&n.nodeType===1;n=n.parentElement){const pos=getComputedStyle(n).position;
	if(pos==='fixed'||pos==='sticky'){fixed=true;break;}}
const r=e.getBoundingClientRect();
const de=document.documentElement;
const cs=getComputedStyle(e);
let html='';
try{const oh=e.outerHTML||'';const gi=oh.indexOf('>');
	html=(gi>=0?oh.slice(0,gi+1):oh).slice(0,400);}catch(_){}
return{missed:false,
	selector:selector,elementPath:elementPath,tagName:e.tagName.toLowerCase(),
	html:html,
	role:role,name:name.slice(0,200),immediateText:immediate,nearbyText:nearby,
	rect:{x:r.x+offX,y:r.y+offY,width:r.width,height:r.height},isFixed:fixed,
	framePath:framePath,pageUrl:location.href,title:document.title,
	viewport:{width:window.innerWidth||0,height:window.innerHeight||0,dpr:window.devicePixelRatio||1},
	style:{fontSize:cs.fontSize,lineHeight:cs.lineHeight,fontFamily:cs.fontFamily,
		fontWeight:cs.fontWeight,letterSpacing:cs.letterSpacing,color:cs.color,
		backgroundColor:cs.backgroundColor,display:cs.display,position:cs.position},
	scrollX:window.scrollX||0,scrollY:window.scrollY||0,
	pageW:Math.max(de?de.scrollWidth:0,document.body?document.body.scrollWidth:0),
	pageH:Math.max(de?de.scrollHeight:0,document.body?document.body.scrollHeight:0)};
}`

// AnnotatePick is the topmost element at a viewport point, in the same
// coordinates the live view shows, so a scrolled page still hits right.
// Same-origin frames are entered; a cross-origin frame is the <iframe>.
const AnnotatePick = `function(x,y){
var doc=document,el=null;
for(var d=0;d<8;d++){
	el=doc.elementFromPoint(x,y);
	if(!el)return null;
	var t=el.tagName;
	if(t!=='IFRAME'&&t!=='FRAME')return el;
	var inner=null;
	try{inner=el.contentDocument;}catch(e){}
	if(!inner)return el;
	var r=el.getBoundingClientRect();
	x-=r.left;y-=r.top;doc=inner;
}
return el;}`

// AnnotateMarkerPaint paints the element's outline and the numbered badge as
// plain DOM, so the screenshot shows what the agent is told: the badge
// number matches the [N] line of the annotation note.
const AnnotateMarkerPaint = `function(r,n){
var old=document.getElementById('__nusashell_marker');if(old)old.remove();
var host=document.createElement('div');
host.id='__nusashell_marker';
host.setAttribute('style','position:fixed !important;left:0;top:0;width:0;height:0;z-index:2147483647;pointer-events:none;');
var ring=document.createElement('div');
ring.setAttribute('style','position:fixed !important;left:'+r.x+'px;top:'+r.y+'px;width:'+Math.max(2,r.width)+'px;height:'+Math.max(2,r.height)+'px;border:2px solid #3b82f6 !important;background:rgba(59,130,246,.14) !important;border-radius:3px;box-sizing:border-box;');
var vw=window.innerWidth||1280,vh=window.innerHeight||800;
var bx=r.x+r.width/2,by=r.y;
bx=Math.max(14,Math.min(bx,vw-14));
if(by<14)by=r.y+r.height;
by=Math.max(14,Math.min(by,vh-14));
var badge=document.createElement('div');
badge.setAttribute('style','position:fixed !important;left:'+bx+'px;top:'+by+'px;transform:translate(-50%,-50%);min-width:20px;height:20px;padding:0 5px;border-radius:10px;background:#3b82f6 !important;color:#fff !important;font:600 12px/20px system-ui,-apple-system,"Segoe UI",sans-serif;text-align:center;box-shadow:0 0 0 2px #fff,0 1px 4px rgba(0,0,0,.35);box-sizing:content-box;');
badge.textContent=String(n);
host.appendChild(ring);host.appendChild(badge);
(document.documentElement||document.body).appendChild(host);
// Wait two frames so the pin is painted before the caller screenshots —
// with a timeout fallback: a throttled (backgrounded) tab may starve rAF.
return new Promise(function(res){var t=setTimeout(res,250);requestAnimationFrame(function(){requestAnimationFrame(function(){clearTimeout(t);res()})})});}`

// AnnotateMarkerRemove takes the painted badge down again.
const AnnotateMarkerRemove = `(function(){var m=document.getElementById('__nusashell_marker');if(m)m.remove();return true})()`

// AnnotateRegionPaint strokes a drawn region dashed, so it reads as a drawn
// area rather than an element's box; a null rect (a page mark) paints only
// the badge at the top of the viewport.
const AnnotateRegionPaint = `function(r,n){
var old=document.getElementById('__nusashell_marker');if(old)old.remove();
var host=document.createElement('div');
host.id='__nusashell_marker';
host.setAttribute('style','position:fixed !important;left:0;top:0;width:0;height:0;z-index:2147483647;pointer-events:none;');
var vw=window.innerWidth||1280,vh=window.innerHeight||800;
var bx,by;
if(r){
	var ring=document.createElement('div');
	ring.setAttribute('style','position:fixed !important;left:'+r.x+'px;top:'+r.y+'px;width:'+Math.max(2,r.width)+'px;height:'+Math.max(2,r.height)+'px;border:2px dashed #3b82f6 !important;background:rgba(59,130,246,.10) !important;border-radius:3px;box-sizing:border-box;');
	host.appendChild(ring);
	bx=r.x+r.width/2;by=r.y;
	bx=Math.max(14,Math.min(bx,vw-14));
	if(by<14)by=r.y+r.height;
	by=Math.max(14,Math.min(by,vh-14));
}else{
	bx=vw/2;by=16;
}
var badge=document.createElement('div');
badge.setAttribute('style','position:fixed !important;left:'+bx+'px;top:'+by+'px;transform:translate(-50%,-50%);min-width:20px;height:20px;padding:0 5px;border-radius:10px;background:#3b82f6 !important;color:#fff !important;font:600 12px/20px system-ui,-apple-system,"Segoe UI",sans-serif;text-align:center;box-shadow:0 0 0 2px #fff,0 1px 4px rgba(0,0,0,.35);box-sizing:content-box;');
badge.textContent=String(n);
host.appendChild(badge);
(document.documentElement||document.body).appendChild(host);
return new Promise(function(res){var t=setTimeout(res,250);requestAnimationFrame(function(){requestAnimationFrame(function(){clearTimeout(t);res()})})});}`

// AnnotatePageInfo is the page half of the descriptor, for region and page
// marks.
const AnnotatePageInfo = `(function(){var de=document.documentElement;return{
pageUrl:location.href,title:document.title,
viewport:{width:window.innerWidth||0,height:window.innerHeight||0,dpr:window.devicePixelRatio||1},
scrollX:window.scrollX||0,scrollY:window.scrollY||0,
pageW:Math.max(de?de.scrollWidth:0,document.body?document.body.scrollWidth:0),
pageH:Math.max(de?de.scrollHeight:0,document.body?document.body.scrollHeight:0)}})()`

// AnnotatePicker installs the capture-phase click listener the native
// annotate mode arms: once per page (the __nusaAnnotatePicker marker
// makes a second install a no-op), a click is swallowed before the
// page sees it and recorded on window.__nusaAnnotate as viewport CSS
// pixels with a sequence that grows per pick.
const AnnotatePicker = `(() => {
  if (window.__nusaAnnotatePicker) return true;
  let n = 0;
  const pick = (e) => {
    e.preventDefault();
    e.stopPropagation();
    n += 1;
    window.__nusaAnnotate = {seq: n, x: e.clientX, y: e.clientY};
  };
  window.addEventListener('click', pick, true);
  window.__nusaAnnotatePicker = pick;
  return true;
})()`

// AnnotatePickerOff removes the listener the install added and deletes
// the recorded pick.
const AnnotatePickerOff = `(() => {
  if (window.__nusaAnnotatePicker) {
    window.removeEventListener('click', window.__nusaAnnotatePicker, true);
    delete window.__nusaAnnotatePicker;
  }
  delete window.__nusaAnnotate;
  return true;
})()`

// AnnotatePickerRead answers the last recorded pick, or null.
const AnnotatePickerRead = `(window.__nusaAnnotate || null)`

// AnnotateDescribeAt fuses the chromedp pick + describe pair into one
// evaluate: AnnotatePick finds the element at (x, y) — diving into
// same-origin frames — then AnnotateDescriptor runs bound to it. An
// element inside a frame is described in that frame's own realm (the
// same context chromedp's callFunctionOn picks from the object's id),
// so window, document, location and getComputedStyle read the frame's
// page exactly as the two-call path does; a cross-origin frame's
// element belongs to the top document and is described in place.
func AnnotateDescribeAt(x, y float64) string {
	descJSON, _ := json.Marshal(AnnotateDescriptor)
	return `(() => {
  const el = (` + AnnotatePick + `)(` + strconv.FormatFloat(x, 'g', -1, 64) + `,` + strconv.FormatFloat(y, 'g', -1, 64) + `);
  if (!el || el.nodeType !== 1) return null;
  const w = el.ownerDocument && el.ownerDocument.defaultView;
  if (!w || w === window) return (` + AnnotateDescriptor + `).call(el);
  try {
    w.__nusaAnnotateEl = el;
    const DESC = ` + string(descJSON) + `;
    const fn = '(function(){var e=window.__nusaAnnotateEl;try{return (' + DESC + ').call(e)}finally{delete window.__nusaAnnotateEl}})()';
    return w.eval(fn);
  } catch (_) {
    try { delete w.__nusaAnnotateEl; } catch (_) {}
    return (` + AnnotateDescriptor + `).call(el);
  }
})()`
}
