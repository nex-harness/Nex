package browser

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	defaultMaxSnapshotElements = 200
	defaultMaxSnapshotDOMNodes = 300
)

// BuildSnapshotScript constructs the self-contained page IIFE that builds dual-track
// semantic DOM + actionable elements with stable e1..eN handles stored in window.__nexRefs.
// Supports traversing Open Shadow DOM and same-origin iframes with viewport offset adjustment.
func BuildSnapshotScript(scopeSelector string, maxElements int, includeHidden bool) string {
	if maxElements <= 0 {
		maxElements = defaultMaxSnapshotElements
	}
	selLit := `""`
	if strings.TrimSpace(scopeSelector) != "" {
		selLit = quoteJS(scopeSelector)
	}
	hiddenFlag := "false"
	if includeHidden {
		hiddenFlag = "true"
	}

	return fmt.Sprintf(`(function(){
var MAX=%d;
var DOM_MAX=%d;
var INCLUDE_HIDDEN=%s;
var SCOPE_SEL=%s;
var ACTION_SEL='a[href], button, input:not([type="hidden"]), textarea, select, summary, [contenteditable]:not([contenteditable="false"]), [onclick], [role="button"], [role="link"], [role="textbox"], [role="searchbox"], [role="combobox"], [role="listbox"], [role="option"], [role="checkbox"], [role="radio"], [role="switch"], [role="tab"], [role="menuitem"], [role="menuitemcheckbox"], [role="menuitemradio"], [role="slider"], [role="spinbutton"], [role="treeitem"], [tabindex]:not([tabindex="-1"])';
var DOM_SEL='main, nav, header, footer, aside, section, article, h1, h2, h3, h4, h5, h6, p, li, dt, dd, blockquote, pre, code, caption, th, td, form, legend, figcaption, img[alt], canvas, a[href], button, input:not([type="hidden"]), textarea, select, summary, label, [role="button"], [role="link"], [role="textbox"], [role="searchbox"], [role="combobox"], [role="checkbox"], [role="radio"], [role="switch"], [role="tab"], [role="alert"], [role="status"], [role="dialog"], [role="heading"], [aria-label], [contenteditable]:not([contenteditable="false"]), div, span';
var SEMANTIC_TAGS=/^(main|nav|header|footer|aside|section|article|h[1-6]|p|li|dt|dd|blockquote|pre|code|caption|th|td|form|legend|figcaption|img|canvas|a|button|input|textarea|select|summary|label)$/;
var INTERACTIVE_ROLES=/^(button|link|textbox|searchbox|combobox|listbox|option|checkbox|radio|switch|tab|menuitem|menuitemcheckbox|menuitemradio|slider|spinbutton|treeitem)$/;
function safeId(id){return /^[A-Za-z][A-Za-z0-9_-]*$/.test(id);}
function isHidden(el){
  try{
    if(el.getAttribute&&el.getAttribute('aria-hidden')==='true')return true;
    var st=el.ownerDocument.defaultView.getComputedStyle(el);
    if(!st)return false;
    if(st.display==='none'||st.visibility==='hidden'||st.opacity==='0')return true;
    var r=el.getBoundingClientRect();
    if(r.width<=0&&r.height<=0)return true;
    return false;
  }catch(e){return false;}
}
function directText(el){
  var out='';
  for(var c=el.firstChild;c;c=c.nextSibling){
    if(c.nodeType===3){
      var s=String(c.nodeValue||'').trim();
      if(s)out+=(out?' ':'')+s;
    }
  }
  return out.replace(/\s+/g,' ').trim();
}
function accName(el){
  var n=el.getAttribute('aria-label')||el.getAttribute('alt')||el.getAttribute('title')||el.getAttribute('placeholder')||'';
  if(!n&&el.id&&el.ownerDocument){
    try{
      var lbl=el.ownerDocument.querySelector('label[for="'+CSS.escape(el.id)+'"]');
      if(lbl)n=lbl.innerText||lbl.textContent||'';
    }catch(e){}
  }
  if(!n){n=(el.innerText||el.textContent||'');}
  return String(n||'').trim().replace(/\s+/g,' ').slice(0,120);
}
function semanticName(el,tag){
  var n=el.getAttribute('aria-label')||el.getAttribute('alt')||el.getAttribute('title')||el.getAttribute('placeholder')||'';
  if(!n&&/^(a|button|input|textarea|select|summary)$/.test(tag))n=accName(el);
  return String(n||'').trim().replace(/\s+/g,' ').slice(0,120);
}
function attrsOf(el){
  var out={};
  var keys=['id','href','name','type','placeholder','title','alt','role','aria-label','data-testid','data-test','data-qa'];
  for(var i=0;i<keys.length;i++){
    var v=el.getAttribute(keys[i]);
    if(v!=null&&String(v).trim()!=='')out[keys[i]]=String(v).trim().slice(0,200);
  }
  return out;
}
function depthOf(el){
  var doc=el.ownerDocument;
  if(el===doc.body)return 0;
  var d=0;var p=el.parentElement;
  while(p&&p!==doc.body&&d<24){d++;p=p.parentElement;}
  return d;
}
function semanticText(el,tag){
  if(/^(h[1-6]|p|li|dt|dd|blockquote|pre|code|caption|th|td|label|summary|button|a|option|legend|figcaption)$/.test(tag)){
    return String(el.innerText||el.textContent||'').trim().replace(/\s+/g,' ').slice(0,260);
  }
  if(tag==='div'||tag==='span'){
    return directText(el).slice(0,260);
  }
  return '';
}
function implicitRole(el,tag){
  if(tag==='a'&&el.getAttribute('href')!=null)return 'link';
  if(tag==='button')return 'button';
  if(tag==='select')return 'combobox';
  if(tag==='textarea')return 'textbox';
  if(tag==='summary')return 'button';
  if(tag==='input'){
    var ty=(el.getAttribute('type')||'text').toLowerCase();
    if(ty==='checkbox')return 'checkbox';
    if(ty==='radio')return 'radio';
    if(ty==='button'||ty==='submit'||ty==='reset')return 'button';
    if(ty==='search')return 'searchbox';
    return 'textbox';
  }
  return '';
}
function buildSelector(el){
  if(el.id&&safeId(el.id))return '#'+el.id;
  var parts=[];var cur=el;var depth=0;
  while(cur&&cur.nodeType===1&&depth<6){
    if(cur.id&&safeId(cur.id)){parts.unshift('#'+cur.id);break;}
    var t=cur.tagName.toLowerCase();
    var idx=1;var sib=cur.previousElementSibling;
    while(sib){if(sib.tagName===cur.tagName)idx++;sib=sib.previousElementSibling;}
    parts.unshift(t+':nth-of-type('+idx+')');
    cur=cur.parentElement;depth++;
  }
  return parts.join(' > ');
}
function collectInRoot(root,selector,outList){
  if(!root||typeof root.querySelectorAll!=='function')return;
  var found=root.querySelectorAll(selector);
  for(var i=0;i<found.length;i++){
    outList.push(found[i]);
  }
  var all=root.querySelectorAll('*');
  for(var j=0;j<all.length;j++){
    if(all[j].shadowRoot){
      collectInRoot(all[j].shadowRoot,selector,outList);
    }
  }
}
function collectFrames(rootNode,selector,framePath,offX,offY,outEntries){
  var raw=[];
  collectInRoot(rootNode,selector,raw);
  for(var i=0;i<raw.length;i++){
    outEntries.push({el:raw[i],framePath:framePath,offX:offX,offY:offY});
  }
  var iframes=(rootNode&&rootNode.querySelectorAll)?rootNode.querySelectorAll('iframe'):[];
  for(var f=0;f<iframes.length;f++){
    try{
      var ifr=iframes[f];
      if(!INCLUDE_HIDDEN&&isHidden(ifr))continue;
      var cdoc=ifr.contentDocument;
      if(!cdoc)continue;
      var fr=ifr.getBoundingClientRect();
      var nextPath=framePath?(framePath+'>'+f):String(f);
      collectFrames(cdoc,selector,nextPath,offX+fr.left,offY+fr.top,outEntries);
    }catch(e){}
  }
}
try{window.__nexRefs=new Map();}catch(e){window.__nexRefs=null;}
var elRef=(typeof WeakMap!=='undefined')?new WeakMap():null;
var vw=window.innerWidth||document.documentElement.clientWidth||0;
var vh=window.innerHeight||document.documentElement.clientHeight||0;
var root=document;
if(SCOPE_SEL){
  var scoped=document.querySelector(SCOPE_SEL);
  if(scoped)root=scoped;
}
var actionEntries=[];
collectFrames(root,ACTION_SEL,'',0,0,actionEntries);
var elements=[];var truncated=false;var count=0;
var seenAction=(typeof WeakSet!=='undefined')?new WeakSet():null;
for(var i=0;i<actionEntries.length;i++){
  var entry=actionEntries[i];var el=entry.el;
  if(seenAction){if(seenAction.has(el))continue;seenAction.add(el);}
  if(!INCLUDE_HIDDEN&&isHidden(el))continue;
  var tag=el.tagName.toLowerCase();
  if(tag==='input'&&(el.getAttribute('type')||'').toLowerCase()==='hidden')continue;
  var rawRole=(el.getAttribute('role')||'').toLowerCase();
  if(rawRole&&!INTERACTIVE_ROLES.test(rawRole)&&!/^(a|button|input|textarea|select|summary)$/.test(tag)&&!el.hasAttribute('onclick')&&!el.isContentEditable)continue;
  if(count>=MAX){truncated=true;break;}
  count++;
  var ref='e'+count;
  if(window.__nexRefs)window.__nexRefs.set(ref,el);
  if(elRef)elRef.set(el,ref);
  var r=el.getBoundingClientRect();
  var ax=Math.round(r.left+entry.offX);
  var ay=Math.round(r.top+entry.offY);
  var rect={x:ax,y:ay,width:Math.round(r.width),height:Math.round(r.height)};
  var inViewport=(ay+r.height)>0&&ay<vh&&(ax+r.width)>0&&ax<vw;
  var out={ref:ref,tag:tag,selector:buildSelector(el),rect:rect,in_viewport:inViewport};
  if(entry.framePath)out.frame_path=entry.framePath;
  if(elRef){
    var p=el.parentElement;
    while(p){var pr=elRef.get(p);if(pr){out.parent_ref=pr;break;}p=p.parentElement;}
  }
  var role=rawRole||implicitRole(el,tag);
  if(role)out.role=role;
  var name=accName(el);
  if(name)out.name=name;
  var text=(el.innerText||'').trim().replace(/\s+/g,' ').slice(0,100);
  if(text)out.text=text;
  var attrs=attrsOf(el);
  if(Object.keys(attrs).length)out.attributes=attrs;
  if((tag==='input'||tag==='textarea'||tag==='select')&&el.value!=null&&el.value!==''){
    if((el.getAttribute('type')||'').toLowerCase()==='password'){
      out.value='[REDACTED]';
    }else{
      out.value=String(el.value).slice(0,120);
    }
  }
  if(el.disabled===true)out.disabled=true;
  if(tag==='input'&&(el.type==='checkbox'||el.type==='radio'))out.checked=el.checked===true;
  elements.push(out);
}
var domEntries=[];
collectFrames(root,DOM_SEL,'',0,0,domEntries);
var dom=[];var domTruncated=false;
var seenDOM=(typeof WeakSet!=='undefined')?new WeakSet():null;
for(var di=0;di<domEntries.length;di++){
  var deEntry=domEntries[di];var de=deEntry.el;
  if(seenDOM){if(seenDOM.has(de))continue;seenDOM.add(de);}
  if(!INCLUDE_HIDDEN&&isHidden(de))continue;
  var dtag=de.tagName.toLowerCase();
  var dref=elRef?elRef.get(de):'';
  var drole=(de.getAttribute('role')||'').toLowerCase()||implicitRole(de,dtag);
  var dname=semanticName(de,dtag);
  var dtext=semanticText(de,dtag);
  // Skip non-semantic div/span wrappers that have neither direct text nor interactive ref/role/aria-label.
  if((dtag==='div'||dtag==='span')&&!dref&&!dtext&&!de.getAttribute('aria-label')&&!/^(alert|status|dialog|heading)$/.test(drole)){
    continue;
  }
  // Skip empty structural containers (section/article/main/nav/etc.) without name/text/ref unless landmark.
  if(!dref&&!dtext&&!dname&&SEMANTIC_TAGS.test(dtag)&&/^(div|span|p|li|td|th|label)$/.test(dtag)){
    continue;
  }
  if(dom.length>=DOM_MAX){domTruncated=true;break;}
  var dr=de.getBoundingClientRect();
  var dy=Math.round(dr.top+deEntry.offY);
  var dx=Math.round(dr.left+deEntry.offX);
  var dn={tag:dtag,depth:depthOf(de),in_viewport:(dy+dr.height)>0&&dy<vh&&(dx+dr.width)>0&&dx<vw};
  if(dref)dn.ref=dref;
  if(drole)dn.role=drole;
  if(dname)dn.name=dname;
  if(dtext)dn.text=dtext;
  var dattrs=attrsOf(de);
  if(Object.keys(dattrs).length)dn.attributes=dattrs;
  dom.push(dn);
}
var webmcp=[];
try{
  var mc=navigator&&navigator.modelContext;
  if(mc){
    var rawTools=(typeof mc.getTools==='function'?mc.getTools():(Array.isArray(mc.tools)?mc.tools:null));
    if(Array.isArray(rawTools)){
      for(var wi=0;wi<rawTools.length&&wi<32;wi++){
        var wt=rawTools[wi];
        if(wt&&wt.name)webmcp.push(String(wt.name));
      }
    }
  }
}catch(e){}
return {url:location.href,title:document.title,viewport:{width:vw,height:vh},webmcp_tools:webmcp.length?webmcp:undefined,dom:dom,dom_truncated:domTruncated,elements:elements,truncated:truncated};
})()`, maxElements, defaultMaxSnapshotDOMNodes, hiddenFlag, selLit)
}

// FormatCompactSnapshot renders a Snapshot into a concise, LLM-friendly indented ARIA/DOM
// outline that uses 60-80% fewer tokens than raw JSON while preserving all interactive [eN] refs.
func FormatCompactSnapshot(snap Snapshot) string {
	var sb strings.Builder
	sb.WriteString("URL: ")
	sb.WriteString(snap.URL)
	sb.WriteByte('\n')
	if snap.Title != "" {
		sb.WriteString("Title: ")
		sb.WriteString(snap.Title)
		sb.WriteByte('\n')
	}
	fmt.Fprintf(&sb, "Viewport: %dx%d", snap.Viewport.Width, snap.Viewport.Height)
	if snap.ConsoleErrorsCount > 0 {
		fmt.Fprintf(&sb, " | Console errors: %d", snap.ConsoleErrorsCount)
	}
	if snap.DOMTruncated || snap.Truncated {
		sb.WriteString(" | Truncated: true")
	}
	sb.WriteByte('\n')
	if snap.PendingDialog != nil {
		fmt.Fprintf(&sb, "Pending dialog (%s): %q — call handle_dialog first\n", snap.PendingDialog.Type, snap.PendingDialog.Message)
	}
	if len(snap.WebMCPTools) > 0 {
		fmt.Fprintf(&sb, "WebMCP tools: %s\n", strings.Join(snap.WebMCPTools, ", "))
	}
	sb.WriteString("---\n")

	elByRef := make(map[string]SnapshotElement, len(snap.Elements))
	for _, el := range snap.Elements {
		elByRef[el.Ref] = el
	}
	emittedRefs := make(map[string]bool, len(snap.Elements))

	// Normalize indentation depth relative to minimum observed depth so output stays compact.
	minDepth := 100
	for _, n := range snap.DOM {
		if n.Depth < minDepth {
			minDepth = n.Depth
		}
	}
	if minDepth == 100 {
		minDepth = 0
	}

	writeIndent := func(depth int) {
		rel := depth - minDepth
		if rel < 0 {
			rel = 0
		}
		if rel > 6 {
			rel = 6
		}
		for i := 0; i < rel; i++ {
			sb.WriteString("  ")
		}
	}

	writeElementLine := func(depth int, el SnapshotElement) {
		writeIndent(depth)
		label := el.Role
		if label == "" {
			label = el.Tag
		}
		sb.WriteString(label)
		name := el.Name
		if name == "" {
			name = el.Text
		}
		if name != "" {
			fmt.Fprintf(&sb, " %q", name)
		}
		fmt.Fprintf(&sb, " [%s]", el.Ref)
		if el.Value != "" {
			fmt.Fprintf(&sb, " value=%q", el.Value)
		} else if ph := el.Attributes["placeholder"]; ph != "" && ph != name {
			fmt.Fprintf(&sb, " placeholder=%q", ph)
		}
		if el.Checked != nil {
			fmt.Fprintf(&sb, " checked=%v", *el.Checked)
		}
		if el.Disabled {
			sb.WriteString(" disabled")
		}
		if href := el.Attributes["href"]; href != "" && el.Tag == "a" {
			if len(href) > 96 {
				href = href[:96] + "..."
			}
			fmt.Fprintf(&sb, " href=%q", href)
		}
		if el.FramePath != "" {
			fmt.Fprintf(&sb, " frame=%s", el.FramePath)
		}
		if !el.InViewport {
			sb.WriteString(" (offscreen)")
		}
		sb.WriteByte('\n')
	}

	for _, n := range snap.DOM {
		if n.Ref != "" {
			if el, ok := elByRef[n.Ref]; ok {
				emittedRefs[n.Ref] = true
				writeElementLine(n.Depth, el)
				continue
			}
		}
		// Non-interactive semantic or leaf text node
		text := n.Text
		if text == "" {
			text = n.Name
		}
		if text == "" {
			// Emit landmarks / canvas / named containers even without text
			if n.Tag != "canvas" && n.Tag != "img" && n.Role != "dialog" && n.Role != "alert" {
				continue
			}
		}
		writeIndent(n.Depth)
		label := n.Tag
		if n.Role != "" && n.Role != n.Tag {
			label = n.Role
		}
		sb.WriteString(label)
		if text != "" {
			fmt.Fprintf(&sb, " %q", text)
		}
		if !n.InViewport {
			sb.WriteString(" (offscreen)")
		}
		sb.WriteByte('\n')
	}

	// Append any actionable elements that didn't appear in DOM (e.g. due to DOM truncation).
	var remaining []SnapshotElement
	for _, el := range snap.Elements {
		if !emittedRefs[el.Ref] {
			remaining = append(remaining, el)
		}
	}
	if len(remaining) > 0 {
		sb.WriteString("---\nInteractive elements:\n")
		for _, el := range remaining {
			writeElementLine(0, el)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// quoteJS produces a JavaScript-safe JSON string literal (including escaping U+2028/U+2029).
func quoteJS(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	out := string(b)
	out = strings.ReplaceAll(out, "\u2028", `\u2028`)
	out = strings.ReplaceAll(out, "\u2029", `\u2029`)
	return out
}
