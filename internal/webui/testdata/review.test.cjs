const {test} = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {runInNewContext} = require('node:vm');
const {actionState, validDate, suggestionEdit} = require('../assets/review.js');
const base = {reviewed:true,writable:true,status:'ready',changed:false,approved:false,valid:true,submitting:false};
test('saved review and approval govern actions', () => {
  assert.equal(actionState(base).apply,true);
  assert.equal(actionState(base).save,false);
  for (const state of [{reviewed:false},{changed:true},{valid:false},{writable:false},{status:'waiting'},{status:'completed'},{submitting:true}]) assert.equal(actionState({...base,...state}).apply,false,JSON.stringify(state));
  assert.equal(actionState({...base,approved:true,changed:true}).label,'Save and apply');
  assert.equal(actionState({...base,reviewed:false}).label,'Save and apply');
  assert.equal(actionState({...base,approved:true,status:'waiting'}).save,true);
  assert.equal(actionState({...base,approved:true,changed:true,status:'completed'}).apply,true);
  assert.equal(actionState({...base,approved:true,status:'completed'}).apply,false);
  assert.equal(actionState({...base,approved:true,validated:false}).save,false);
  assert.equal(actionState({...base,validated:false}).apply,false);
});
test('calendar dates match server supported precisions', () => {
 for (const value of ['1970','1970-01','2000-02-29','2024-10-24','198x-xx-xx','198X-XX-XX','1985-xx-xx','1985-01-xx','1985-12-XX']) assert.equal(validDate(value),true,value);
 for (const value of ['','0000','1970-00','1970-13','1900-02-29','1970-02-30','1970-1','1970-01-01-extra','0000-xx-xx','1985-00-xx','1985-13-xx','198x-01-xx','1985-xx-01','19xx-xx-xx','198x','1985-xx','1985-01-x']) assert.equal(validDate(value),false,value);
});
test('a completed recording without show notes offers optional manual tagging', () => {
  const passed = {...base, status:'completed', reviewed:false, noShowNotes:true};
  assert.deepEqual(actionState({...passed, valid:false}), {
    save:false, apply:false, label:'Save and apply', help:'Enter and approve tags to apply changes manually.'
  });
  assert.equal(actionState({...passed, changed:true, approved:true}).apply,true);
});
function setup(options={}, fetch, checksumPreview=false, initialArtwork) {
 const node = tag => ({tag, disabled:true, textContent:'', events:{}, children:[],
   addEventListener(name,fn){
    const earlier=this.events[name];
    this.events[name]=earlier ? event=>{ earlier(event); return fn(event); } : fn;
   },
   append(...nodes){this.children.push(...nodes);},
   replaceChildren(){this.children=[];},
 });
 const input = (name,value,type='text') => ({name,value,type,checked:false});
 const fields = [input('artist','Band'),input('album','Concert'),input('date','1970'),input('date_unknown','yes','checkbox'),input('track_file','t01.flac'),input('track_title','Song'),input('track_artist',''),input('track_disc','1'),input('track_number','1'),input('approve','yes','checkbox')];
 if (options.secondTrack) fields.push(input('track_file','t02.flac'),input('track_title','Encore'),input('track_artist',''),input('track_disc','1'),input('track_number','2'));
 if (fetch) fields.push(input('csrf','token'),input('id','one'),input('fingerprint','source'));
 fields.namedItem = name => fields.find(f=>f.name===name);
 const form = Object.assign(node(),{elements:fields,dataset:{reviewed:'true',writable:'true',status:'ready',...options},checkValidity:()=>true});
 const nodes = {'review-form':form,'save-review':node(),'apply-review':node(),'review-help':node()};
 if (options.omitDiscTags) fields.push(input('omit_disc_tags','yes','checkbox'));
 if (options.showDiscNumbers) {
  const labels = input('show_disc_numbers','yes','checkbox');
  labels.checked = Boolean(options.labelsSuggested);
  labels.dataset = {suggested:String(labels.checked)};
  fields.push(labels);
  nodes['show-disc-label'] = Object.assign(node(),{hidden:true,textContent:'early show'});
  const disc = fields.namedItem('track_disc');
  disc.defaultValue = disc.value;
  disc.parentElement = {querySelector:() => nodes['show-disc-label']};
  const number = fields.namedItem('track_number');
  number.defaultValue = number.value;
 }
 if (initialArtwork) {
  const {option, image} = initialArtwork;
  fields.push({...input('artwork',option.value),selectedOptions:[option]});
  const preview = nodes['artwork-preview'] = node();
  nodes['artwork-preview-status'] = node();
  if (image) preview.append(Object.assign(node('img'), image));
  preview.querySelector = () => preview.children[0];
  preview.replaceChildren = (...children) => { preview.children = children; };
 }
 if (options.filenamePreview || checksumPreview) {
  if (options.filenamePreview) fields.push(input('filename_format','%d - %n %t.%e'));
  if (checksumPreview) for (const id of ['refresh-checksum-preview','checksum-preview','report-preview','report-rows']) nodes[id]=node();
  fields.push(
    Object.assign(input('rename_files','yes','checkbox'), {checked:true}),
    Object.assign(input('cleanup_md5','yes','checkbox'), {checked:true}),
    input('track_skip','t01.flac','checkbox'),
  );
  if (options.secondTrack) fields.push(input('track_skip','t02.flac','checkbox'));
  const preview = Object.assign(node(), {dataset:{original:'t01.flac'}});
  fields.namedItem('track_file').closest = () => ({querySelector:() => preview});
 }
 if (fetch) {
  for (const id of ['note-suggestions','find-note-suggestions','note-suggestion-status','note-suggestion-results']) nodes[id]=node();
  for (const el of fields) {
   el.focus = ()=>{};
   el.dispatchEvent = event=>form.events[event.type]({target:el});
  }
 }
 const timers = new Map();
 let timer = 0;
 const window = Object.assign(node(),{
   setTimeout(fn){timers.set(++timer, fn); return timer;},
   clearTimeout(id){timers.delete(id);},
   location:{href:'http://localhost/recording?id=1',origin:'http://localhost',pathname:'/recording',search:'?id=1'},confirm:()=>false});
 const document = Object.assign(node(),{getElementById:id=>nodes[id],createElement:node,querySelectorAll:()=>[]});
 runInNewContext(readFileSync(require('node:path').join(__dirname,'../assets/review.js'),'utf8'),{document,window,URL,URLSearchParams,FormData:class extends URLSearchParams {},Event,navigator:{},fetch});
 async function checkCompanions() {
  const pending = [...timers.values()];
  timers.clear();
  assert.equal(pending.length, 1);
  await pending[0]();
 }
 return {form,fields,nodes,window,document,checkCompanions};
}
test('omitting disc tags requires approval and disc 1 for every included track', () => {
 const {form,fields,nodes} = setup({omitDiscTags:true});
 const omit = fields.namedItem('omit_disc_tags');
 const approve = fields.namedItem('approve');
 const disc = fields.namedItem('track_disc');
 approve.checked = true;
 omit.checked = true;
 form.events.change({target:omit});
 assert.equal(approve.checked,false);
 assert.equal(nodes['apply-review'].disabled,true);
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['apply-review'].textContent,'Save and apply');
 assert.equal(nodes['apply-review'].disabled,false);
 disc.value = '2';
 form.events.input({target:disc});
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['save-review'].disabled,true);
 assert.equal(nodes['apply-review'].disabled,true);
 assert.match(nodes['review-help'].textContent,/disc 1/);
 disc.value = '1';
 form.events.input({target:disc});
 omit.checked = false;
 form.events.change({target:omit});
 assert.equal(nodes['apply-review'].textContent,'Apply saved review');
});
test('show disc labels preview verified numbers and require fresh approval', () => {
 const {form,fields,nodes} = setup({showDiscNumbers:true});
 const show = fields.namedItem('show_disc_numbers');
 const approve = fields.namedItem('approve');
 const disc = fields.namedItem('track_disc');
 const label = nodes['show-disc-label'];
 assert.equal(label.hidden,true);
 assert.equal(nodes['apply-review'].textContent,'Apply saved review');
 approve.checked = true;
 show.checked = true;
 form.events.change({target:show});
 assert.equal(label.hidden,false);
 assert.equal(approve.checked,false);
 assert.equal(nodes['save-review'].disabled,true);
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['save-review'].disabled,false);
 disc.value = '2';
 form.events.input({target:disc});
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(label.hidden,true);
 assert.equal(nodes['save-review'].disabled,true);
 assert.match(nodes['review-help'].textContent,/verified disc and track numbers/);
 disc.value = '1';
 form.events.input({target:disc});
 show.checked = false;
 form.events.change({target:show});
 assert.equal(label.hidden,true);
 assert.equal(nodes['apply-review'].textContent,'Apply saved review');
});
test('suggested labels are an approvable change on a completed recording', () => {
 const {form,fields,nodes,window} = setup({showDiscNumbers:true,labelsSuggested:true,status:'completed',reviewed:'false'});
 const show = fields.namedItem('show_disc_numbers');
 const approve = fields.namedItem('approve');
 assert.equal(show.checked,true);
 assert.equal(nodes['show-disc-label'].hidden,false);
 assert.equal(nodes['apply-review'].disabled,true);
 window.events.beforeunload({preventDefault(){throw new Error('prompted for an untouched defaults suggestion');}});
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['apply-review'].disabled,false);
 assert.equal(nodes['apply-review'].textContent,'Save and apply');
 show.checked = false;
 form.events.change({target:show});
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['apply-review'].disabled,true);
});
test('dirty in-app links require confirmation and avoid a second unload prompt', () => {
 const {fields,form,window,document}=setup();
 fields.namedItem('album').value='Edited'; form.events.input();
 const link={href:'http://localhost/settings',target:'',hasAttribute:()=>false};
 let prevented=false;
 const click={button:0,target:{closest:()=>link},preventDefault(){prevented=true;}};
 document.events.click(click); assert.equal(prevented,true);
 window.confirm=()=>true; prevented=false;
 document.events.click(click); assert.equal(prevented,false);
 window.events.beforeunload({preventDefault(){throw new Error('duplicate prompt');}});
 window.events.pageshow();
 window.events.beforeunload({preventDefault(){prevented=true;}}); assert.equal(prevented,true);
});
test('editing an approved review resets approval and guards navigation until submit', () => {
 const {form,fields,window}=setup();
 const approve=fields.namedItem('approve');
 approve.checked=true; form.events.change({target:approve});
 const title=fields.namedItem('track_title');
 title.value='Changed'; form.events.input({target:title});
 assert.equal(approve.checked,false);
 let prevented=false;
 const event={preventDefault(){prevented=true;}};
 window.events.beforeunload(event);
 assert.equal(prevented,true); assert.equal(event.returnValue,'');
 title.value='Song'; form.events.input({target:title});
 prevented=false; window.events.beforeunload(event); assert.equal(prevented,false);
 title.value='Changed'; form.events.input({target:title});
 approve.checked=true; form.events.change({target:approve});
 form.events.submit({preventDefault(){throw new Error('valid submission blocked');}});
 prevented=false; window.events.beforeunload(event); assert.equal(prevented,false);
});
test('DOM edits, exact reverts, approval, and submitting protect both buttons', () => {
 const {form,fields,nodes,window}=setup();
 const apply=nodes['apply-review'], save=nodes['save-review'];
 assert.equal(apply.disabled,false); assert.equal(save.disabled,true);
 fields.namedItem('track_title').value='Edited'; form.events.input();
 assert.equal(apply.disabled,true); assert.equal(apply.textContent,'Save and apply');
 fields.namedItem('track_title').value='Song'; form.events.input();
 assert.equal(apply.disabled,false); assert.equal(apply.textContent,'Apply saved review');
 fields.namedItem('approve').checked=true; form.events.change();
 assert.equal(save.disabled,false); assert.equal(apply.textContent,'Save and apply');
 let prevented=false;
 form.events.submit({submitter:apply,preventDefault(){prevented=true;}});
 assert.equal(prevented,false); assert.equal(form.action,"/apply"); assert.equal(apply.disabled,true); assert.equal(save.disabled,true);
 form.events.submit({submitter:apply,preventDefault(){prevented=true;}});
 assert.equal(prevented,true);
 window.events.pageshow(); assert.equal(apply.disabled,false);
});
test('DOM invalid dates, blank titles, and approval block forged submits',()=>{
 const {form,fields,nodes}=setup({reviewed:'false'});
 assert.equal(nodes['apply-review'].disabled,true);
 let blocked=false;
 form.events.submit({submitter:nodes['save-review'],preventDefault(){blocked=true;}});
 assert.equal(blocked,true);
 fields.namedItem('approve').checked=true;
 for (const [name,value] of [['date','1970-02-30'],['track_title',' '],['track_disc','0']]) {
  const field=fields.namedItem(name), old=field.value; field.value=value; form.events.input();
  assert.equal(nodes['save-review'].disabled,true,name); field.value=old;
 }
 form.events.input(); assert.equal(nodes['save-review'].disabled,false);
});
test('artwork preview follows the selection and ignores late image events', () => {
 const first = {value:'a.jpg',textContent:'a.jpg',dataset:{previewUrl:'/artwork?candidate=a'}};
 const next = {value:'b.png',textContent:'b.png',dataset:{previewUrl:'/artwork?candidate=b'}};
 const none = {value:'',textContent:'Keep existing artwork',dataset:{}};
 const {form,fields,nodes} = setup({}, undefined, false, {option:first,image:{
  getAttribute:() => first.dataset.previewUrl, complete:true,naturalWidth:400,
 }});
 const artwork=fields.namedItem('artwork');
 const preview=nodes['artwork-preview'], status=nodes['artwork-preview-status'];
 const original=preview.children[0];
 assert.equal(original.hidden,false);
 assert.equal(original.alt,'Artwork preview for a.jpg');
 assert.equal(status.textContent,'');
 function select(option) {
  artwork.value=option.value;
  artwork.selectedOptions=[option];
  form.events.input({target:artwork});
  form.events.change({target:artwork});
 }
 select(next);
 const second=preview.children[0];
 assert.notEqual(second,original);
 assert.equal(second.src,next.dataset.previewUrl);
 assert.equal(second.hidden,true);
 original.events.error();
 assert.match(status.textContent,/Loading/);
 second.events.load();
 assert.equal(second.hidden,false);
 select(none);
 second.events.error();
 assert.deepEqual(preview.children,[]);
 assert.equal(status.textContent,'');
 select(first);
 const failed=preview.children[0];
 failed.events.error();
 assert.equal(failed.hidden,true);
 assert.match(status.textContent,/Could not load/);
});
test('review displays the planned filenames and blocks approval on a filename conflict', async () => {
 let conflict = false;
 const fetch = async url => {
  assert.equal(url, '/preview-filenames');
  return conflict ? {ok:false,text:async () => 'Destination exists'} :
    {ok:true,json:async () => ['1977-05-08 - t01 Song.flac']};
 };
 const {fields,form,nodes,checkCompanions} = setup({filenamePreview:true},fetch);
 assert.equal(nodes['apply-review'].disabled,true);
 await checkCompanions();
 const label = fields.namedItem('track_file').closest().querySelector();
 assert.equal(label.textContent,'Proposed: 1977-05-08 - t01 Song.flac');
 assert.equal(label.hidden,false);
 conflict = true;
 fields.namedItem('track_title').value='Another song';
 form.events.input();
 await checkCompanions();
 assert.equal(nodes['review-help'].textContent,'Destination exists');
 assert.equal(nodes['apply-review'].disabled,true);
 assert.equal(label.hidden,true);
});
test('companion preview checks the draft automatically and replaces stale results', async () => {
 const blocker = 'This manifest blocks renaming';
 const pending = [];
 const fetch = url => {
  assert.equal(url, '/preview-checksums');
  return new Promise(resolve => pending.push(preview => resolve({ok:true,json:async()=>preview})));
 };
 const {form,fields,nodes,checkCompanions} = setup({reviewed:'false',status:'needs-review'}, fetch, true);
 const result = nodes['checksum-preview'];
 const approve = fields.namedItem('approve');
 const initial = checkCompanions();
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['apply-review'].disabled,true);
 assert.match(nodes['review-help'].textContent,/Checking companion files/);
 pending.shift()({changes:'Keep artwork entry.',blocker});
 await initial;
 assert.equal(nodes['apply-review'].disabled,true);
 assert.equal(nodes['save-review'].disabled,false);
 assert.equal(result.textContent,'Keep artwork entry.\n'+blocker);
 assert.equal(nodes['review-help'].textContent,blocker);

 const cleanup = fields.namedItem('cleanup_md5');
 cleanup.checked = false;
 form.events.input({target:cleanup});
 form.events.change({target:cleanup});
 const outdated = checkCompanions();
 cleanup.checked = true;
 form.events.change({target:cleanup});
 const latest = checkCompanions();
 pending.pop()({changes:'Update verified fingerprints in notes.txt.'});
 await latest;
 pending.shift()({changes:'Keep artwork entry.',blocker});
 await outdated;
 assert.equal(result.hidden,false);
 assert.equal(result.textContent,'Update verified fingerprints in notes.txt.');
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['apply-review'].disabled,false);
});
test('text edits invalidate the companion preview without starting another check', async () => {
 const fetch = async () => ({ok:true,json:async()=>({changes:'Keep the checksum manifest.'})});
 const {form,fields,nodes,checkCompanions} = setup({}, fetch, true);
 await checkCompanions();
 const title = fields.namedItem('track_title');
 title.value = 'Edited title';
 form.events.input({target:title});
 const refresh = nodes['refresh-checksum-preview'];
 assert.equal(refresh.hidden,false);
 assert.match(nodes['checksum-preview'].textContent,/Refresh to check/);
 refresh.events.click();
 await checkCompanions();
 assert.equal(refresh.hidden,true);
 assert.equal(nodes['checksum-preview'].textContent,'Keep the checksum manifest.');
});
test('AutoFFP approval waits for the companion preview of the final accepted tracks', async () => {
 const pending = [];
 const fetch = url => {
  assert.equal(url, '/preview-checksums');
  return new Promise(resolve => pending.push(changes => resolve({ok:true,json:async()=>({changes})})));
 };
 const {form,fields,nodes,checkCompanions} = setup({reviewed:'false',status:'needs-review',autoFfp:'true',secondTrack:true}, fetch, true);
 const save = nodes['save-review'], apply = nodes['apply-review'];
 const initial = checkCompanions();
 const skip = fields.find(field => field.name === 'track_skip' && field.value === 't02.flac');
 skip.checked = true;
 form.events.input({target:skip});
 const title = fields.namedItem('track_title');
 for (const value of ['Edited', 'Edited title']) {
  title.value = value;
  form.events.input({target:title});
 }
 assert.equal(nodes['refresh-checksum-preview'].hidden,false);
 const approve = fields.namedItem('approve');
 approve.checked = true;
 form.events.input({target:approve});
 form.events.change({target:approve});
 const current = checkCompanions();
 assert.equal(pending.length,2);
 pending.shift()('Keep the standalone fingerprint file.');
 await initial;
 for (const button of [save,apply]) {
  assert.equal(button.disabled,true);
  let blocked = false;
  form.events.submit({submitter:button,preventDefault(){blocked=true;}});
  assert.equal(blocked,true);
 }
 pending.shift()('Rebuild the standalone fingerprint file.');
 await current;
 assert.match(nodes['checksum-preview'].textContent,/Rebuild/);
 assert.equal(save.disabled,false);
 assert.equal(apply.disabled,false);
});
test('report preview follows the draft and blocks unsafe changes with automatic fingerprints off', async () => {
 const previews = [
  {changes:'Update shntool filenames in report.txt.', reportRows:'report.txt\n 1:02.34 01 Song.flac'},
  {blocker:'Cannot match the report to the recording.'},
 ];
 const fetch = async () => ({ok:true,json:async()=>previews.shift()});
 const {form,fields,nodes,checkCompanions} = setup({hasReports:'true'}, fetch, true);
 await checkCompanions();
 assert.equal(nodes['report-preview'].hidden,false);
 assert.match(nodes['report-rows'].textContent,/01 Song.flac/);
 const title = fields.namedItem('track_title');
 title.value = 'New title';
 form.events.input({target:title});
 assert.equal(nodes['report-preview'].hidden,true);
 assert.equal(nodes['report-rows'].textContent,'');
 const approve = fields.namedItem('approve');
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['save-review'].disabled,true);
 await checkCompanions();
 assert.equal(nodes['save-review'].disabled,true);
 assert.equal(nodes['apply-review'].disabled,true);
 assert.match(nodes['review-help'].textContent,/Cannot match/);
});

test('a failed companion check can be retried for the same draft', async () => {
 let calls = 0;
 const fetch = async () => {
  if (++calls === 1) return {ok:false,text:async()=> 'Companions are still being validated.'};
  return {ok:true,json:async()=>({changes:'Keep the checksum manifest.'})};
 };
 const {nodes,checkCompanions} = setup({}, fetch, true);
 const retry = nodes['refresh-checksum-preview'];
 const result = nodes['checksum-preview'];
 assert.equal(retry.hidden,true);
 await checkCompanions();
 assert.equal(retry.hidden,false);
 assert.equal(result.textContent,'Companions are still being validated.');
 retry.events.click();
 assert.equal(retry.hidden,true);
 await checkCompanions();
 assert.equal(result.textContent,'Keep the checksum manifest.');
});
test('DOM keeps actions disabled before library validation',()=>{
 const {form,fields,nodes}=setup({validated:'false'});
 fields.namedItem('approve').checked=true; form.events.change();
 assert.equal(nodes['save-review'].disabled,true);
 assert.equal(nodes['apply-review'].disabled,true);
 assert.match(nodes['review-help'].textContent,/validation is still running/);
});

test('city-only suggestion can build an album and retain chosen parts through later edits', () => {
 const draft = {date:'1999-10-23', dateUnknown:false, album:'1999-10-23'};
 const city = {field:'CITY', value:'Montréal', albumSafe:true, current:draft.album};
 const first = suggestionEdit(city,draft,{album:null});
 assert.equal(first.value,'1999-10-23 - Montréal');
 const venue = {...city,field:'VENUE',value:'Theatre'};
 const second = suggestionEdit(venue,{...draft,album:first.value},first.selection);
 assert.equal(second.value,'1999-10-23 - Theatre, Montréal');
 const date = suggestionEdit({field:'DATE',value:'1999-10-24'},{...draft,album:second.value},second.selection);
 assert.equal(date.album,'1999-10-24 - Theatre, Montréal');
 assert.equal(suggestionEdit(venue,{...draft,album:'My album'},second.selection),null);
 assert.equal(suggestionEdit({...city,albumSafe:false},draft,{album:null}),null);
 assert.equal(suggestionEdit(city,{...draft,dateUnknown:true},{album:null}).value,'Montréal');
 assert.equal(suggestionEdit(city,{...draft,date:'2000-03-15'},{album:null}).value,'2000-03-15 - Montréal');
});

test('fetching suggestions shows source evidence and does not edit or approve the form', async () => {
 const calls=[];
 const fetch = async (path, options) => {
  calls.push([path,options.method,Object.fromEntries(options.body)]);
  return {ok:true,status:200,json:async()=>[{
   field:'CITY',value:'Montréal',note:'info.txt',line:1,quote:'Montréal',context:'🎶 Montréal <literal>',
   start:2,end:10,albumSafe:true,current:'Concert',
  }]};
 };
 const {form,fields,nodes}=setup({reviewed:'false',status:'needs-review'},fetch);
 const approve = fields.namedItem('approve');
 approve.checked=true;
 form.events.change({target:approve});
 const request=nodes['find-note-suggestions'];
 assert.equal(calls.length,0);
 await request.events.click();
 assert.deepEqual(calls,[['/note-suggestions','POST',{id:'one',csrf:'token',fingerprint:'source'}]]);
 assert.equal(fields.namedItem('album').value,'Concert');
 assert.equal(approve.checked,true);
 const card=nodes['note-suggestion-results'].children[0];
 const evidence=card.children.find(node=>node.tag==='pre');
 assert.equal(evidence.children[0],'🎶 ');
 assert.equal(evidence.children[1].tag,'mark');
 assert.equal(evidence.children[1].textContent,'Montréal');
 assert.equal(evidence.children[2],' <literal>');
 const use=card.children.find(node=>node.textContent==='Use in draft');
 use.events.click();
 assert.equal(fields.namedItem('album').value,'1970 - Montréal');
 assert.equal(approve.checked,false);
 assert.equal(nodes['save-review'].disabled,true);
 assert.equal(calls.length,1);
});

test('a stale suggestion response leaves the draft unchanged', async () => {
 const {fields,nodes}=setup({reviewed:'false'},async()=>({ok:false,status:409}));
 await nodes['find-note-suggestions'].events.click();
 assert.match(nodes['note-suggestion-status'].textContent,/Refresh the review/);
 assert.deepEqual(nodes['note-suggestion-results'].children,[]);
 assert.equal(fields.namedItem('album').value,'Concert');
});

test('date suggestion updates an untouched generated album and preserves a custom album', () => {
 const date = {field:'DATE', current:'1999-10-23', value:'1999-10-24', albumSafe:true, currentAlbum:'1999-10-23 - Theatre, Montréal', album:'1999-10-24 - Theatre, Montréal', albumVenue:'Theatre', albumCity:'Montréal'};
 const draft = {date:date.current, dateUnknown:false, album:date.currentAlbum};
 assert.equal(suggestionEdit(date,draft,{album:null}).album,'1999-10-24 - Theatre, Montréal');
 assert.equal(suggestionEdit(date,{...draft,album:'My album'},{album:null}).album,undefined);
 assert.equal(suggestionEdit({...date,albumVenue:'',currentAlbum:date.current,album:date.value},{...draft,album:draft.date},{album:null}).album,date.value);
});

test('a busy suggestion response allows retry without editing the draft', async () => {
 const {fields,nodes}=setup({reviewed:'false'},async()=>({ok:false,status:429}));
 const request = nodes['find-note-suggestions'];
 await request.events.click();
 assert.match(nodes['note-suggestion-status'].textContent,/Try again/);
 assert.equal(request.disabled,false);
 assert.equal(fields.namedItem('album').value,'Concert');
});

test('each note copies its displayed text or selects it for manual copying without a review form', async () => {
  const notes = [{textContent: 'first'}, {textContent: '\nsecond & <note>\n', focus() { this.focused = true; }}];
  const statuses = [{}, {}];
  const buttons = notes.map((_, i) => ({
    hidden: true,
    closest: () => ({querySelector: () => statuses[i]}),
    getAttribute: () => String(i),
    addEventListener(type, listener) { this.click = listener; },
  }));
  const range = {selectNodeContents(node) { this.node = node; }};
  const selection = {removeAllRanges() {}, addRange(value) { this.range = value; }};
  const document = {querySelectorAll: () => buttons, getElementById: id => notes[id], createRange: () => range};
  const copied = [];
  const navigator = {clipboard: {writeText: async text => copied.push(text)}};
  runInNewContext(readFileSync(require('node:path').join(__dirname, '../assets/review.js'), 'utf8'),
    {document, window: {getSelection: () => selection}, navigator});
  assert.equal(buttons[1].hidden, false);
  await buttons[1].click();
  assert.deepEqual(copied, [notes[1].textContent]);
  assert.equal(statuses[1].textContent, 'Notes copied.');
  navigator.clipboard = undefined;
  await buttons[1].click();
  assert.equal(selection.range.node, notes[1]);
  assert.equal(notes[1].focused, true);
  assert.match(statuses[1].textContent, /Copy command/);
  assert.equal(statuses[0].textContent, undefined);
});

test('a new approval checks FFP changes without blocking the unchanged saved review', async () => {
 const previews = [
  {changes:'No checksum manifest changes are planned.'},
  {changes:'Create /recording/recording.ffp'},
  {changes:'No checksum manifest changes are planned.'},
 ];
 const fetch = async () => ({ok:true,json:async()=>previews.shift()});
 const {form,fields,nodes,checkCompanions} = setup({autoFfpOnApproval:'true'}, fetch, true);
 const approve = fields.namedItem('approve');
 await checkCompanions();
 assert.equal(nodes['apply-review'].disabled,false);
 assert.equal(nodes['apply-review'].textContent,'Apply saved review');
 approve.checked = true;
 form.events.change({target:approve});
 assert.equal(nodes['save-review'].disabled,true);
 assert.equal(nodes['apply-review'].disabled,true);
 await checkCompanions();
 assert.equal(nodes['checksum-preview'].textContent,'Create /recording/recording.ffp');
 assert.equal(nodes['save-review'].disabled,false);
 assert.equal(nodes['apply-review'].textContent,'Save and apply');
 approve.checked = false;
 form.events.change({target:approve});
 await checkCompanions();
 assert.equal(nodes['apply-review'].disabled,false);
 assert.equal(nodes['apply-review'].textContent,'Apply saved review');
 assert.match(nodes['checksum-preview'].textContent,/No checksum manifest changes/);
});

test('filename settings retain the current draft when old responses arrive', async () => {
  const defaultFormat = '%n %t.%e';
  const node = (properties = {}) => ({
    events: {},
    addEventListener(name, listener) { this.events[name] = listener; },
    ...properties,
  });
  const input = node({
    value: defaultFormat, validationMessage: '',
    setCustomValidity(message) { this.validationMessage = message; },
  });
  const name = node({textContent: '01 Morning Dew.flac', hidden: false});
  const feedback = node({textContent: '', hidden: true});
  const reset = node({dataset: {default: defaultFormat}});
  const nodes = {
    'filename-settings': {elements: {namedItem: () => input}},
    'filename-example-name': name,
    'filename-example-message': feedback,
    'filename-reset': reset,
  };
  const timers = new Map();
  const requests = [];
  let nextTimer = 0;
  runInNewContext(readFileSync(require('node:path').join(__dirname, '../assets/review.js'), 'utf8'), {
    document: {getElementById: id => nodes[id], querySelectorAll: () => []},
    window: {
      setTimeout(callback) { timers.set(++nextTimer, callback); return nextTimer; },
      clearTimeout(id) { timers.delete(id); },
    },
    URLSearchParams,
    FormData: class extends URLSearchParams {
      constructor() { super({filename_format: input.value, csrf: 'token'}); }
    },
    fetch: (url, options) => new Promise(resolve => requests.push({url, ...options, resolve})),
  });
  function previewDraft(value) {
    input.value = value;
    input.events.input();
    return runTimer();
  }
  function runTimer() {
    assert.equal(timers.size, 1);
    const [[id, callback]] = timers;
    timers.delete(id);
    return callback();
  }

  assert.equal(timers.size, 0);
  assert.equal(name.textContent, '01 Morning Dew.flac');
  const first = previewDraft('%s %t.%e');
  const invalid = previewDraft('%q');
  const latest = previewDraft('%s %t.%e');
  for (const [index, request] of requests.entries()) {
    assert.equal(request.url, '/settings/filename-example');
    assert.equal(request.method, 'POST');
    assert.equal(request.body.get('csrf'), 'token');
    assert.equal(request.body.get('filename_format'), index === 1 ? '%q' : '%s %t.%e');
  }
  requests[2].resolve({ok: true, text: async () => 's1t01 Morning Dew.flac'});
  await latest;
  requests[1].resolve({status: 400, text: async () => 'unknown filename format token %q'});
  requests[0].resolve({status: 400, text: async () => 'old response for the same value'});
  await Promise.all([first, invalid]);
  assert.equal(name.textContent, 's1t01 Morning Dew.flac');
  assert.equal(input.validationMessage, '');

  const invalidDraft = previewDraft('%n %t');
  requests[3].resolve({status: 400, text: async () => 'filename format must end with .%e'});
  await invalidDraft;
  assert.equal(feedback.textContent, 'filename format must end with .%e');
  assert.equal(input.validationMessage, feedback.textContent);
  assert.equal(name.hidden, true);

  reset.events.click();
  assert.equal(input.value, defaultFormat);
  assert.equal(input.validationMessage, '');
  const restored = runTimer();
  requests[4].resolve({ok: true, text: async () => '01 Morning Dew.flac'});
  await restored;
  assert.equal(name.textContent, '01 Morning Dew.flac');
  assert.equal(name.hidden, false);
  assert.equal(feedback.hidden, true);
});
