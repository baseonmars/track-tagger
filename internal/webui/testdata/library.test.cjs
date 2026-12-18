const {test}=require('node:test');
const assert=require('node:assert/strict');
const {readFileSync}=require('node:fs');
const {runInNewContext}=require('node:vm');
const {ordered}=require('../assets/status.js');
const {pageItems}=require('../assets/library.js');
test('search, status groups, dates, direction and stable ids compose before paging',()=>{
 const items=[{id:'b',title:'same',artist:'Band',relativePath:'tour/show',date:'',statusCode:'ready',tracks:2},{id:'a',title:'same',artist:'Band',relativePath:'tour/show',date:'1970',statusCode:'ready',tracks:2},{id:'c',title:'Else',artist:'Other',date:'1969',statusCode:'ready',playbackOnly:true}];
 for(const direction of ['asc','desc']) assert.equal(ordered([{id:'a',title:'a',lastModified:'0'},{id:'b',title:'b',lastModified:'123'}],{filter:'all',sort:'modified',direction})[1].id,'a');
 for(const direction of ['asc','desc'])assert.equal(ordered(items,{filter:'all',sort:'date',direction,pin:false})[2].id,'b');
 assert.deepEqual(ordered(items,{filter:'playback-only',sort:'artist'}).map(x=>x.id),['c']);
 assert.deepEqual(ordered(items,{filter:'all',sort:'tracks',direction:'desc',search:'TOUR'}).map(x=>x.id),['a','b']);
 const many=Array.from({length:5000},(_,i)=>({id:String(i),title:String(i),statusCode:'ready'}));
 assert.equal(pageItems(ordered(many,{filter:'all',sort:'alphabetical'}),50).length,100);
});
test('5000 recordings create at most 100 compact data rows and paging preserves focus',()=>{
 class Node{constructor(tag){this.tag=tag;this.dataset={};this.children=[];this.events={};this.parentElement={};this.scrollLeft=0;}append(...n){this.children.push(...n);}replaceChildren(...n){this.children=n;}setAttribute(){}addEventListener(k,f){this.events[k]=f;}querySelectorAll(){return this.children.flatMap(n=>[...(n.dataset.focus?[n]:[]),...n.querySelectorAll()]);}get lastElementChild(){return this.children.at(-1);}focus(){document.activeElement=this;}}
 const nodes=Object.fromEntries(['library-data','recording-library','library-pagination',...['filter','sort','pin','group','search','direction'].map(k=>'recording-'+k)].map(id=>[id,new Node('div')]));
 nodes['library-data'].textContent=JSON.stringify(Array.from({length:5000},(_,i)=>({id:String(i),title:'Title '+i,status:'Ready',statusCode:'ready',tracks:1,lastModified:'0',issues:[]})));
 const main = {dataset: {validated: 'true', phase: 'ready'}};
 let ready;const document={documentElement:{dataset:{layout:'compact'}},querySelector:()=>main,getElementById:id=>nodes[id],createElement:t=>new Node(t),addEventListener:(_,f)=>ready=f};
 const window={TrackTaggerLibrary:require('../assets/status.js'),addEventListener(){},scrollTo(){},scrollY:0};
 runInNewContext(readFileSync(require.resolve('../assets/library.js'),'utf8'),{document,window,URLSearchParams});ready();
 const lib=nodes['recording-library'];assert.equal(lib.children[0].children[1].children.length,100);
 const sort=lib.children[0].children[0].children[0].children[0].children[0];document.activeElement=sort;sort.events.click();assert.equal(document.activeElement.dataset.focus,'sort-status');
 lib.scrollLeft=17;lib.updateCards(JSON.parse(nodes['library-data'].textContent));assert.equal(lib.scrollLeft,17);assert.equal(document.activeElement.dataset.focus,'sort-status');
 nodes['library-pagination'].children[2].events.click();assert.equal(lib.children[0].children[1].children.length,100);
 const updated = [
  {id:'done',title:'Completed',status:'Completed',statusCode:'completed',tracks:1,issues:null},
  {id:'review',title:'Needs review',status:'Needs review',statusCode:'needs-review',tracks:1,issues:['Check performer']},
 ];
 lib.updateCards(updated);
 const compactRows = lib.children[0].children[1].children;
 assert.equal(compactRows.find(row=>row.dataset.id==='done').lastElementChild.children.length,0);
 const details = compactRows.find(row=>row.dataset.id==='review').lastElementChild.children[0];
 assert.equal(details.tag, 'details');
 assert.equal(details.children[0].textContent, '1 check');

 const failed = {id:'scan & 1', title:'Concert', statusCode:'failed', status:'Could not finish', ready:false, action:'View error', issues:['Open the recording to see why the check failed.']};
 const waiting = {...failed, id:'sync', statusCode:'waiting', action:'View details'};
 const recovery = {...failed, id:'recovery', statusCode:'recovery-pending', status:'Recovery pending', ready:true, action:'View recovery details'};
 lib.updateCards([failed, waiting, recovery, {...failed, id:'write', ready:true, action:'Review recording', issues:['First', 'Second']}]);
 const failedRows = lib.children[0].children[1].children;
 const scan = failedRows.find(row=>row.dataset.id===failed.id);
 const title = scan.children[2].children[0];
 const action = scan.lastElementChild.children[0];
 assert.equal(title.textContent, 'Concert');
 assert.equal(action.tag, 'a');
 assert.equal(action.textContent, 'View error');
 assert.equal(action.href, '/recording?id=scan+%26+1');
 assert.equal(action.href, title.href);
 assert.notEqual(action.dataset.focus, title.dataset.focus);
 const sync = failedRows.find(row=>row.dataset.id==='sync');
 assert.equal(sync.lastElementChild.children[0].textContent, 'View details');
 const pendingRecovery = failedRows.find(row=>row.dataset.id==='recovery');
 assert.equal(pendingRecovery.lastElementChild.children[0].textContent, 'View recovery details');
 assert.equal(pendingRecovery.lastElementChild.children[0].href, '/recording?id=recovery');
 const write = failedRows.find(row=>row.dataset.id==='write');
 assert.equal(write.lastElementChild.children[0].children[0].textContent, '2 checks');

 document.documentElement.dataset.layout='classic';
 lib.updateCards(updated);
 const [reviewCard, completedCard] = lib.children;
 assert.equal(reviewCard.children[0].lastElementChild.className,'issue-summary');
 assert.equal(completedCard.children[0].lastElementChild.className,'count');

 main.dataset.validated = 'false';
 main.dataset.phase = 'validating';
 lib.updateCards([]);
 assert.equal(lib.children.length, 0);
 assert.equal(nodes['library-pagination'].children.length, 0);

 const checking = {id:'pending', title:'Pending', status:'Checking files', statusCode:'loading', tracks:3, issues:['Old check']};
 lib.updateCards([checking]);
 assert.equal(lib.children[0].children[0].lastElementChild.textContent, '3 audio files');
 document.documentElement.dataset.layout = 'compact';
 lib.updateCards([checking, {...checking, id:'unknown', tracks:0}]);
 const pendingRows = lib.children[0].children[1].children;
 assert.equal(pendingRows[0].children[4].textContent, '3');
 assert.equal(pendingRows[1].children[4].textContent, 'Pending');
 for (const row of pendingRows) {
   assert.equal(row.lastElementChild.textContent, 'Pending');
   assert.equal(row.lastElementChild.children.length, 0);
 }

 const settling = {...waiting, id:'available', title:'Alpha', ready:true, action:'Review recording', status:'Review available'};
 const mixed = [settling, {...waiting,status:'Waiting for files'}];
 nodes['recording-group'].checked=true;
 nodes['recording-group'].events.change();
 lib.updateCards(mixed);
 const groupedRows = lib.children[0].children[1].children;
 assert.equal(groupedRows[0].children[0].textContent, 'Waiting or settling');
 assert.equal(groupedRows[1].children[0].textContent, 'Review available');
 assert.equal(groupedRows[2].children[0].textContent, 'Waiting for files');
 document.documentElement.dataset.layout='classic';
 lib.updateCards(mixed);
 assert.equal(lib.children[0].textContent, 'Waiting or settling');
 nodes['recording-filter'].value='waiting';
 nodes['recording-filter'].events.change();
 assert.equal(lib.children.length, 2);
 lib.updateCards([...mixed, recovery]);
 nodes['recording-filter'].value='recovery-pending';
 nodes['recording-filter'].events.change();
 assert.equal(lib.children.length, 1);
 assert.equal(lib.children[0].lastElementChild.textContent, 'View recovery details');

 main.dataset.validated = 'true';
 main.dataset.phase = 'ready';
 lib.updateCards([]);
 assert.equal(lib.lastElementChild.textContent, 'No recordings found yet');
});

test('layout preference is applied synchronously and storage failures stay usable',()=>{
 const code=readFileSync(require.resolve('../assets/layout.js'),'utf8');
 for(const value of ['classic','invalid',null]){let ready;const doc={documentElement:{dataset:{}},addEventListener:(_,f)=>ready=f,getElementById:()=>null};runInNewContext(code,{document:doc,localStorage:{getItem:()=>value}});assert.equal(doc.documentElement.dataset.layout,value==='classic'?'classic':'compact');ready();}
 let ready,change;const feedback={},choice={addEventListener:(_,f)=>change=f};const doc={documentElement:{dataset:{}},addEventListener:(_,f)=>ready=f,getElementById:id=>id==='layout-choice'?choice:feedback};
 runInNewContext(code,{document:doc,localStorage:{getItem(){throw Error('blocked');},setItem(){throw Error('blocked');}}});assert.equal(doc.documentElement.dataset.layout,'compact');ready();choice.value='classic';change();assert.equal(doc.documentElement.dataset.layout,'classic');assert.match(feedback.textContent,/storage is unavailable/);
});
