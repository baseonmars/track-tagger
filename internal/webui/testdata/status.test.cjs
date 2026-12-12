const {test} = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {runInNewContext} = require('node:vm');
const {join} = require('node:path');
const code = readFileSync(join(__dirname, '../assets/status.js'), 'utf8');
const {ordered, preferences, savePreferences, storageKey} = require('../assets/status.js');

test('library orders exact statuses, timestamps, titles and ids', () => {
  const items = [
    {id:'z',title:'Beta',statusCode:'ready',lastModified:'100'},
    {id:'b',title:'alpha',statusCode:'needs-review',lastModified:'90'},
    {id:'a',title:'alpha',statusCode:'needs-review',lastModified:'90'},
    {id:'c',title:'Missing',statusCode:'completed',lastModified:'0'},
    {id:'d',title:'Old',statusCode:'playback-only',lastModified:'80'},
  ];
  const ids = p => ordered(items,p).map(x=>x.id).join(',');
  assert.equal(ids({filter:'all',sort:'modified',pin:true,group:false}),'a,b,z,d,c');
  assert.equal(ids({filter:'all',sort:'modified',pin:false,group:false}),'z,a,b,d,c');
  assert.equal(ids({filter:'ready',sort:'modified',pin:true,group:true}),'z');
  assert.equal(ids({filter:'all',sort:'alphabetical',pin:false,group:false}),'a,b,z,c,d');
  assert.equal(ids({filter:'all',sort:'modified',pin:false,group:true}),'a,b,z,c,d');
  assert.equal(ids({filter:'completed',sort:'modified',pin:false,group:false}),'c');
});

test('library sort directions retain their column defaults', () => {
  const items = [
    {id:'a',title:'Alpha',artist:'Alpha',date:'2000',tracks:1,statusCode:'completed',issues:[],lastModified:'10'},
    {id:'b',title:'Beta',artist:'Beta',date:'2001',tracks:2,statusCode:'ready',issues:['review'],lastModified:'20'},
  ];
  for (const sort of ['modified', 'alphabetical', 'artist', 'date', 'tracks', 'status', 'issues']) {
    const ids = direction => ordered(items, {filter:'all',sort,pin:false,group:false,...(direction ? {direction} : {})}).map(item => item.id);
    assert.deepEqual(ids(), sort === 'modified' ? ['b','a'] : ['a','b'], `${sort} default`);
    assert.deepEqual(ids('asc'), ['a','b'], `${sort} ascending`);
    assert.deepEqual(ids('desc'), ['b','a'], `${sort} descending`);
  }
});

test('library preferences restore valid values and survive unavailable storage', () => {
  const values = new Map();
  const storage = {getItem:key=>values.get(key)||null,setItem:(key,value)=>values.set(key,value)};
  const selected = {filter:'completed',sort:'alphabetical',pin:false,group:true};
  savePreferences(storage, selected);
  assert.deepEqual(preferences(storage), selected);
  values.set(storageKey,'{"filter":"broken"}');
  assert.deepEqual(preferences(storage), {filter:'all',sort:'modified',pin:true,group:false});
  assert.deepEqual(preferences({getItem(){throw Error('denied')}}), {filter:'all',sort:'modified',pin:true,group:false});
  assert.doesNotThrow(()=>savePreferences({setItem(){throw Error('denied')}},selected));
});

test('progress poll leaves a detail form alone and slows after validation', async () => {
  const timers = [];
  const form = {unchanged: 'user edits'};
  const progress = {textContent: '', hidden: false};
  const main = {dataset: {phase: 'validating', validated: 'false', generation:'0', recordingId:'one', recordingReady:'false'}};
  const document = {
    querySelector: () => main,
    getElementById: id => ({'scan-progress': progress, 'recording-library': null, 'review-form': form})[id],
  };
  let requested = 0;
  const window = {setTimeout: (fn, delay) => { timers.push({fn, delay}); }};
  const fetch = async (url, options) => {
    assert.equal(url, '/status'); assert.equal(options.cache, 'no-store');
    requested++;
    return {ok: true, json: async () => requested === 1
      ? {phase:'validating', validated:false, scanned:1, total:2}
      : {phase:'ready', validated:true, scanned:2, total:2, recordings:[{id:'one',ready:true}]}};
  };
  runInNewContext(code, {document, window, fetch});
  assert.equal(timers.length, 1);
  assert.equal(timers[0].delay,1000);
  await timers.shift().fn();
  assert.match(progress.textContent, /1 of 2/);
  assert.equal(timers.length, 1);
  assert.equal(timers[0].delay,1000);
  await timers.shift().fn();
  assert.match(progress.textContent, /Refresh it to review/);
  assert.equal(timers.length, 1);
  assert.equal(timers[0].delay, 5000);
  assert.equal(form.unchanged, 'user edits');
});

test('a pending recording that fails offers a refresh until the error is visible', async () => {
  const timers = [];
  const progress = {};
  const main = {dataset: {phase:'validating', validated:'false', recordingId:'one', recordingReady:'false'}};
  const elements = {'scan-progress': progress};
  const document = {querySelector: () => main, getElementById: id => elements[id]};
  const status = {phase:'ready', validated:true, recordings:[{id:'one', ready:false, statusCode:'failed'}]};
  const fetch = async () => ({ok:true, json:async () => status});
  runInNewContext(code, {document, window:{setTimeout: fn => timers.push(fn)}, fetch});
  await timers.shift()();
  assert.match(progress.textContent, /Refresh.*error/);
  assert.equal(progress.hidden, false);
  elements['validation-error'] = {};
  await timers.shift()();
  assert.equal(progress.hidden, true);

  status.recordings[0].statusCode = 'waiting';
  await timers.shift()();
  assert.match(progress.textContent, /Refresh to see which file/);
  elements['waiting-for-scan'] = {};
  await timers.shift()();
  assert.equal(progress.hidden, true);
  status.recordings[0].ready = true;
  await timers.shift()();
  assert.match(progress.textContent, /Recording details are available/);
});

test('only interrupted, form-free previews reload once when the recording becomes available', async () => {
  for (const page of ['validation-error', 'waiting-for-scan', 'loading', 'review-form']) {
    const timers = [];
    const progress = {};
    const main = {dataset: {phase:'ready', validated:'true', recordingId:'one', recordingReady:'false'}};
    const elements = {'scan-progress': progress, [page]: {}};
    if (page === 'review-form') elements['validation-error'] = {};
    const document = {querySelector: () => main, getElementById: id => elements[id]};
    const selected = {id:'one', ready:false, statusCode:'waiting'};
    const fetch = async () => ({ok:true, json:async () => ({phase:'ready', validated:true, recordings:[selected]})});
    let reloads = 0;
    const window = {
      history: {state: {keep:1}, replaceState(state) { this.state = state; }},
      location: {reload: () => reloads++},
      setTimeout: fn => timers.push(fn),
    };
    runInNewContext(code, {document, window, fetch});
    await timers.shift()();
    assert.equal(reloads, 0);
    selected.ready = true;
    await timers.shift()();
    if (page === 'loading' || page === 'review-form') {
      assert.equal(reloads, 0);
    } else {
      assert.equal(reloads, 1);
      assert.equal(window.history.state.keep, 1);
      assert.equal(timers.length, 0);
      // Another scan could interrupt the preview before the reload finishes.
      runInNewContext(code, {document, window, fetch});
      await timers.shift()();
      assert.equal(reloads, 1);
    }
    assert.match(progress.textContent, /Recording details are available/);
  }
});

test('validated recording can still need review', async () => {
  const timers=[];
  const progress={textContent:'',hidden:false};
  const main={dataset:{phase:'validating',validated:'false',generation:'0',recordingId:'one',recordingReady:'false'}};
  const document={querySelector:()=>main,getElementById:id=>({'scan-progress':progress})[id]||null};
  const fetch=async()=>({ok:true,json:async()=>({phase:'validating',validated:false,generation:1,scanned:1,total:4,recordings:[{id:'one',ready:true,statusCode:'needs-review'}]})});
  runInNewContext(code,{document,window:{setTimeout:(fn,delay)=>timers.push({fn,delay})},fetch});
  await timers.shift().fn();
  assert.match(progress.textContent,/Recording details are available/);
  assert.equal(progress.hidden,false);
  assert.equal(timers[0].delay,1000);
});

test('progress distinguishes discovery, validation and an empty finished scan', async () => {
  const timers = [];
  const progress = {};
  const main = {dataset: {phase:'validating', validated:'false', generation:'1'}};
  const renders = [];
  const library = {updateCards: cards => renders.push({validated: main.dataset.validated, cards})};
  const document = {querySelector: () => main, getElementById: id => ({
    'scan-progress': progress, 'recording-library': library,
  })[id]};
  const statuses = [
    {phase:'validating', validated:false, generation:1, scanned:0, total:0},
    {phase:'validating', validated:false, generation:2, scanned:0, total:3, recordings:[{id:'one', tracks:2}]},
    {phase:'ready', validated:true, generation:2, scanned:0, total:0},
  ];
  const fetch = async () => ({ok:true, json:async () => statuses.shift()});
  runInNewContext(code, {document, window:{setTimeout: fn => timers.push(fn)}, fetch});
  await timers.shift()();
  assert.equal(progress.textContent, 'Discovering recordings…');
  await timers.shift()();
  assert.match(progress.textContent, /0 of 3/);
  assert.equal(renders[0].cards[0].tracks, 2);
  await timers.shift()();
  assert.deepEqual(renders.map(render => render.validated), ['false', 'true']);
  assert.equal(progress.hidden, true);
});

test('history page does not poll or ask to refresh a recording',()=>{
  let timers=0;
  const document={querySelector:()=>({dataset:{phase:'validating',validated:'false'}}),getElementById:()=>null};
  runInNewContext(code,{document,window:{setTimeout:()=>timers++}});
  assert.equal(timers,0);
});
