import test from 'node:test';
import assert from 'node:assert/strict';
import { API } from '../api.mjs';
import { details } from '../details.mjs';
import { models, deleteModel, testModel } from '../models.mjs';
import { deploymentForm, discoverModels, discoveryDetails } from '../model-discovery.mjs';
import { providerCardInfo } from '../model-catalog-details.mjs';
import { modelKey, modelIdentity, modelQuery, modelInferenceTarget, discoveryKey, discoveryIdentity, nextSearchPage, searchPath, searchSelection, discoveryRows } from '../model-data.mjs';
import { inspectDeployment } from '../deployments.mjs';
import { workloadKey } from '../workload-data.mjs';
import { acceptedInstallOptions, installReview, installProvider } from '../provider-install.mjs';
import { providerService, remoteOllama, providerVersions } from '../provider-lifecycle.mjs';
import { providerOperation } from '../provider-actions.mjs';
import { installDOM, find, named, button, walk, drain } from './dom-fixture.mjs';

const model = { name: 'org/model:Q4', node: 'worker one', assigned_app: 'engine', source_repo: 'huggingface', source_id: 'org/model', size: 123 };
const discovery = { provider: 'huggingface', api_id: 'org/model', display_name: 'Example model' };
const gguf = { engine: 'engine', runtime: 'engine', version: '1', format: 'gguf', revision: 'a'.repeat(40), files: ['search-sample.gguf', 'weights-Q4-00001-of-00002.gguf'] };
const entry = { key: 'engine', name: 'Engine' };
const plan = { plan_id: 'reviewed-1', provider: 'engine-runtime', version: 'v2', action: 'install', steps: [{ step: 0, description: 'Prepare', command: 'prepare' }, { step: 1, description: 'Activate', command: '' }], resolved_install: { selected_components: [] } };
function fixture(t, api = {}) {
  const root = installDOM(t), controller = new AbortController(), calls = [], routes = [];
  t.after(() => controller.abort());
  const p = { root, current: () => !controller.signal.aborted, scope: { signal: controller.signal }, state: { node_name: 'coordinator' }, syncActivity() {},
    go: (...args) => { routes.push(args); }, api: { canLeave: () => true, canChange: () => true,
      data: async (path, options = {}) => { calls.push({ path, ...options }); return {}; },
      request: async (path, options = {}) => { calls.push({ path, ...options }); return {}; },
      list: async (path, options = {}) => { calls.push({ path, ...options }); return []; }, ...api } };
  return { root, p, calls, routes, controller, owner: () => details(p, 'Details', () => {}) };
}
const click = async (root, label) => { button(root, label).dispatchEvent(new Event('click')); await drain(); };
const submit = async root => { find(root, item => item.tag === 'form').dispatchEvent(new Event('submit', { cancelable: true })); await drain(); };

test('model setup tests client-shaped tool calls and keeps incomplete evidence inconclusive', async t => {
  const f = fixture(t);
  let reply;
  f.p.api = new API({ fetcher: async (path, request) => {
    assert.equal(path, '/v1/chat/completions');
    assert.equal(request.headers['X-Node'], model.node);
    assert.equal(request.headers['X-CSRF-Token'], 'session-proof');
    const body = JSON.parse(request.body);
    assert.equal(body.model, modelInferenceTarget(model).model);
    assert.equal(body.tool_choice, 'auto');
    assert.equal(body.tools.length, 1);
    assert.deepEqual(body.tools[0].function.parameters.required, ['key']);
    return Response.json(reply(body.tools[0].function.name));
  } });
  f.p.api.state = { csrf: 'session-proof' };
  await testModel(f.p, model, () => {});
  for (const [finish_reason, args, expected] of [
    ['tool_calls', '{"key":"router-check"}', /Tool calling verified/],
    ['tool_calls', { key: 'router-check' }, /no matching structured tool call/i],
    ['tool_calls', '{"key":"wrong"}', /no matching structured tool call/i],
    ['length', '{"key":"router-check"}', /output limit/],
  ]) {
    reply = name => ({ choices: [{ finish_reason, message: { tool_calls: [{ function: { name, arguments: args } }] } }] });
    await click(f.root, 'Test tool calling');
    assert.match(f.root.textContent, expected);
  }
  assert.deepEqual(f.p.api.pending.size, 0);
});

test('stopping the model tool test cancels the inference request', async t => {
  const f = fixture(t, { request: (_path, { signal }) => new Promise((_, reject) => {
    signal.addEventListener('abort', () => reject(signal.reason), { once: true });
  }) });
  await testModel(f.p, model, () => {});
  await click(f.root, 'Test tool calling');
  assert.ok(button(f.root, 'Test chat').disabled);
  await click(f.root, 'Stop');
  assert.match(f.root.textContent, /Test stopped/);
  assert.equal(button(f.root, 'Test tool calling').disabled, false);
});

test('vLLM configuration links open the selected checkpoint and only published generation defaults', t => {
  const root = installDOM(t);
  const url = 'https://huggingface.co/example/checkpoint';
  const selected = { ...discovery, url, compatibility: { ...gguf, engine: 'vllm', format: 'safetensors', files: [] } };
  function linkTargets(names) {
    root.replaceChildren(providerCardInfo(selected, { siblings: names.map(rfilename => ({ rfilename })) }).links);
    return new Map(walk(root).filter(node => node.tag === 'a').map(node => [node.textContent, node.getAttribute('href')]));
  }
  const base = url + '/blob/' + gguf.revision + '/';
  const links = linkTargets(['config.json', 'generation_config.json']);
  assert.equal(links.get('Checkpoint configuration'), base + 'config.json');
  assert.equal(links.get('Generation defaults'), base + 'generation_config.json');
  assert.equal(linkTargets(['config.json', 'example/generation_config.json']).has('Generation defaults'), false);
});

test('model identity retains the exact node/provider/registry/source, and opaque search cursors survive', () => {
  assert.deepEqual(modelIdentity(model), { name: model.name, node: model.node, provider: model.assigned_app, registry: model.source_repo, source_id: model.source_id });
  assert.equal(modelKey(model), 'worker%20one/engine/huggingface/org%2Fmodel%3AQ4/org%2Fmodel');
  assert.equal(modelKey({ ...model, source_id: undefined }), 'worker%20one/engine/huggingface/org%2Fmodel%3AQ4');
  assert.deepEqual(Object.fromEntries(modelQuery(model)), { model: model.name, node: 'worker one', provider: 'engine', registry: 'huggingface', source_id: 'org/model' });
  assert.deepEqual(discoveryIdentity(discoveryKey(discovery)), { provider: discovery.provider, api_id: discovery.api_id });
  assert.deepEqual(discoveryIdentity(discoveryKey({ ...discovery, compatibility: gguf })), { provider: 'engine', api_id: 'org/model', revision: gguf.revision });
  const next = nextSearchPage({ pagination: { has_next: true, cursor: { next: 'opaque+/=cursor' } } });
  assert.deepEqual(next, { cursor: 'opaque+/=cursor' });
  assert.equal(new URL('http://fixture' + searchPath({ provider: 'huggingface', ...next })).searchParams.get('cursor'), 'opaque+/=cursor');
  assert.equal(nextSearchPage({ pagination: { has_next: true, offset: 30, cursor: {} } }), undefined);
  assert.deepEqual(nextSearchPage({ pagination: { has_next: true, offset: 30, limit: 30 } }), { offset: 60 });
});

test('declared client filtering and sorting stay out of upstream query parameters', () => {
  const selection = searchSelection({ name: 'cloud', client_filter: true, client_sorts: ['price'] }, { query: 'model', sort: 'price' });
  assert.equal(selection.query, ''); assert.equal(selection.sort, '');
  const results = ['missing', '2', '0'].map((price, index) => ({ discovery: { provider: 'cloud', api_id: `model-${index}`, price_prompt: price === 'missing' ? undefined : price } }));
  assert.deepEqual(discoveryRows(results, selection).map(item => item.discovery.price_prompt), ['0', '2', undefined]);
  assert.equal(searchSelection({ name: 'registry' }, { sort: 'newest' }).sort, 'lastModified');
});

test('cloud discovery queries and sorts the full catalog despite legacy page hints', () => {
  const source = { name: 'openai', is_cloud: true, client_filter: true, client_sorts: ['name', 'newest', 'price'] };
  const name = searchSelection(source, { query: 'mini', sort: 'name' });
  assert.equal(name.query, 'mini');
  assert.equal(name.viewQuery, '');
  assert.equal(name.viewSort, '');
  assert.equal(name.sort, 'name');
  assert.equal(name.order, 'asc');
  assert.equal(searchSelection(source, { sort: 'newest' }).sort, 'date');
  assert.equal(searchSelection(source, { sort: 'price' }).viewSort, 'price');
});

test('discovery pagination uses the server cursor and stale provider reads cannot replace newer results', async t => {
  let oldRead;
  const f = fixture(t, { data: async path => {
    f.calls.push({ path });
    if (path === '/search?type=providers') return { results: [{ name: 'a', sort_options: [] }, { name: 'b', sort_options: [] }] };
    const query = new URL('http://fixture' + path).searchParams;
    if (query.get('cursor')) return { results: [{ discovery: { provider: 'a', api_id: 'next-page' } }], pagination: {} };
    if (query.get('provider') === 'b') return new Promise(resolve => { oldRead = resolve; });
    return { results: [{ discovery: { provider: 'a', api_id: 'current' } }], pagination: { has_next: true, cursor: { next: 'opaque=+' } } };
  } });
  await discoverModels(f.p);
  const source = named(f.root, 'discovery_provider');
  assert.equal(source.value, '');
  assert.equal(f.calls.length, 1);
  source.value = 'a'; source.dispatchEvent(new Event('change')); await drain();
  await click(f.root, 'Next');
  assert.equal(new URL('http://fixture' + f.calls.at(-1).path).searchParams.get('cursor'), 'opaque=+');
  source.value = 'b'; source.dispatchEvent(new Event('change')); await drain();
  source.value = 'a'; source.dispatchEvent(new Event('change')); await drain();
  oldRead({ results: [{ discovery: { provider: 'b', api_id: 'STALE' } }], pagination: {} }); await drain();
  assert.doesNotMatch(f.root.textContent, /STALE/); assert.match(f.root.textContent, /current/);
});

test('a hosted provider only presents its own registerable models', async t => {
  const f = fixture(t, { data: async path => path === '/search?type=providers' ?
    { results: [{ name: 'openrouter', is_cloud: true, connection_ready: true }] } :
    { results: [
      { discovery: { provider: 'openrouter', api_id: 'openrouter/auto', is_cloud: true } },
      { discovery: { provider: 'openai', api_id: 'other-provider', is_cloud: true } },
      { discovery: { provider: 'openrouter', api_id: 'local-row' } },
    ] } });
  await discoverModels(f.p);
  const provider = named(f.root, 'discovery_provider');
  provider.value = 'openrouter'; provider.dispatchEvent(new Event('change')); await drain();
  assert.match(f.root.textContent, /openrouter\/auto/);
  assert.doesNotMatch(f.root.textContent, /other-provider|local-row/);
});

const importProvider = { name: 'vllm', registry: 'huggingface', weight_format: 'safetensors', manual_huggingface: true,
  discovery_supported: false, discovery_available: false };
const importPreview = { model_id: 'community/new-model', manual_selection: {
  engine: 'vllm', runtime: 'vllm', format: 'safetensors', architecture: 'new_family', revision: 'b'.repeat(40),
} };

test('direct import is independently advertised and cancels inspection on edit, close or provider change', async t => {
  const inspections = [];
  const f = fixture(t, { data: async (path, options) => {
    if (path === '/search?type=providers') return { results: [importProvider,
      { ...importProvider, name: 'older', manual_huggingface: false }, { name: 'ollama' }] };
    if (path.startsWith('/registries/')) return new Promise(resolve => inspections.push({ resolve, signal: options.signal }));
    throw new Error('Unexpected request to ' + path);
  } });
  await discoverModels(f.p);
  const provider = named(f.root, 'discovery_provider');
  const setProvider = async name => { provider.value = name; provider.dispatchEvent(new Event('change')); await drain(); };
  assert.equal(button(f.root, 'Add by model ID').hidden, true);
  await setProvider('older');
  assert.equal(button(f.root, 'Add by model ID').hidden, true);
  await setProvider('vllm');
  assert.equal(button(f.root, 'Search').disabled, true);
  assert.equal(button(f.root, 'Import from Hugging Face').hidden, false);
  await click(f.root, 'Import from Hugging Face');
  const dialog = find(f.root, item => item.tag === 'dialog');
  await submit(dialog);
  assert.match(dialog.textContent, /Enter a Hugging Face model URL or ID/);
  assert.equal(inspections.length, 0);
  const field = named(dialog, 'huggingface_model');
  field.value = importPreview.model_id; field.dispatchEvent(new Event('input'));
  await submit(dialog);
  await submit(dialog);
  assert.equal(inspections.length, 1);
  field.value = 'community/replacement'; field.dispatchEvent(new Event('input'));
  assert.equal(inspections[0].signal.aborted, true);
  inspections[0].resolve(importPreview); await drain();
  assert.doesNotMatch(dialog.textContent, /Target nodes/);
  await submit(dialog);
  await click(dialog, 'Cancel');
  assert.equal(inspections[1].signal.aborted, true);
  inspections[1].resolve(importPreview); await drain();
  await click(f.root, 'Import from Hugging Face');
  const reopened = find(f.root, item => item.tag === 'dialog');
  named(reopened, 'huggingface_model').value = importPreview.model_id;
  await submit(reopened);
  await setProvider('older');
  assert.equal(inspections[2].signal.aborted, true);
  inspections[2].resolve(importPreview); await drain();
  assert.equal(walk(f.root).some(item => item.tag === 'dialog'), false);
  assert.equal(f.calls.length, 0);
});

test('direct import refuses wrong repository, provider, format, revision and verified-only responses', async t => {
  let preview;
  const f = fixture(t, { data: async path => {
    if (path === '/search?type=providers') return { results: [importProvider] };
    assert.match(path, /^\/registries\/huggingface\/variants\?/);
    return preview;
  } });
  f.p.computeProvider = 'vllm';
  await discoverModels(f.p);
  await click(f.root, 'Import from Hugging Face');
  const dialog = find(f.root, item => item.tag === 'dialog');
  named(dialog, 'huggingface_model').value = 'https://huggingface.co/' + importPreview.model_id;
  for (preview of [
    { ...importPreview, model_id: 'other/model' },
    { ...importPreview, manual_selection: { ...importPreview.manual_selection, engine: 'mlx' } },
    { ...importPreview, manual_selection: { ...importPreview.manual_selection, format: 'mlx' } },
    { ...importPreview, manual_selection: { ...importPreview.manual_selection, revision: 'main' } },
    { ...importPreview, manual_selection: { ...importPreview.manual_selection, version: '0.29.0' } },
    { model_id: importPreview.model_id, compatibility: { ...importPreview.manual_selection, version: '1' } },
    { ...importPreview, compatibility: { ...importPreview.manual_selection, version: '1' } },
  ]) {
    await submit(dialog);
    assert.match(dialog.textContent, /did not return importable weights/);
    assert.doesNotMatch(dialog.textContent, /Target nodes|Review download|Start download/);
  }
  assert.equal(f.calls.length, 0);
});

test('manual placement checks the selected MLX subruntime even on a healthy node', async t => {
  const nodeNames = ['installed', 'other runtime', 'other node', 'unreported', 'unreachable'];
  const writes = [];
  const f = fixture(t, {
    list: async () => nodeNames.map(name => ({ name, health_status: 'healthy', providers: [{ key: 'mlx', state: 'live' }] })),
    request: async () => ({ metadata: { assessments: nodeNames.map(node => ({ node, provider: 'mlx', status: 'fit' })) } }),
    data: async (path, options) => {
      if (path === '/search?type=providers') return { results: [{ ...importProvider, name: 'mlx', weight_format: 'mlx' }] };
      if (path === '/deployments') {
        assert.equal(options.method, 'POST');
        writes.push(options.body);
        return { id: 'mlx-download' };
      }
      if (path.startsWith('/registries/')) return { ...importPreview, features: [{ feature: 'tools', file: 'tools.json', size_bytes: 4 }], manual_selection: {
        ...importPreview.manual_selection, engine: 'mlx', runtime: 'mlx-vlm', format: 'mlx', required_feature: 'vision',
      } };
      const url = new URL(path, 'http://fixture');
      assert.equal(url.pathname, '/providers/mlx/environment');
      assert.equal(url.searchParams.get('runtime'), 'mlx-vlm');
      const node = url.searchParams.get('node');
      if (node === 'unreachable') throw new Error('Disconnected');
      return { provider: 'mlx', node: node === 'other node' ? 'installed' : node,
        runtime: node === 'other runtime' ? 'mlx' : 'mlx-vlm', installed: node !== 'unreported' ? true : undefined };
    },
  });
  f.p.computeProvider = 'mlx';
  await discoverModels(f.p);
  await click(f.root, 'Import from Hugging Face');
  const dialog = find(f.root, item => item.tag === 'dialog');
  named(dialog, 'huggingface_model').value = importPreview.model_id;
  await submit(dialog);
  assert.deepEqual(walk(dialog).map(control => control.getAttribute('name')).filter(name => name?.startsWith('node_')), ['node_installed']);
  named(dialog, 'node_installed').checked = true;
  await click(dialog, 'Review download');
  assert.match(dialog.textContent, /Feature enabled for this downloadvision/);
  assert.doesNotMatch(dialog.textContent, /Optional featurestools/);
  await click(dialog, 'Edit selection');
  named(dialog, 'feature_tools').checked = true;
  await click(dialog, 'Review download');
  assert.match(dialog.textContent, /Optional featurestools/);
  assert.deepEqual(writes, []);
  await submit(dialog);
  assert.deepEqual(writes, [{ model: importPreview.model_id, provider: 'mlx', registry: 'huggingface',
    nodes: ['installed'], format: 'mlx', discovery_revision: importPreview.manual_selection.revision, manual: true, features: ['tools', 'vision'] }]);
});

test('an exact GGUF link must match the provider, selected file and single returned variant after decoding once', async t => {
  const file = 'quant/low precision/model+Q4#2?50%.gguf', encoded = 'quant/low%20precision/model%2BQ4%232%3F50%25.gguf';
  const base = 'https://huggingface.co/' + importPreview.model_id.toUpperCase() + '/resolve/main/';
  const selection = { engine: 'llamacpp', runtime: 'llamacpp', format: 'gguf', revision: importPreview.manual_selection.revision, files: [file] };
  const listing = { model_id: importPreview.model_id, manual_selection: selection, variants: [{ file, architecture: 'llama' }] };
  let preview;
  const f = fixture(t, { data: async path => path === '/search?type=providers' ?
    { results: [{ ...importProvider, name: 'llamacpp', weight_format: 'gguf' }] } : preview });
  f.p.computeProvider = 'llamacpp';
  await discoverModels(f.p);
  await click(f.root, 'Import from Hugging Face');
  const dialog = find(f.root, item => item.tag === 'dialog');
  const input = named(dialog, 'huggingface_model');
  for (const [path, value] of [
    [encoded.replace('quant/', 'quant%2F'), listing], [encoded.replace('quant/', 'Quant/'), listing], [encoded.replace('%2B', '%252B'), listing],
    ['old/../' + encoded, listing], [encoded, { ...listing, manual_selection: { ...selection, engine: 'strata' } }],
    [encoded, { ...listing, manual_selection: { ...selection, files: ['other.gguf'] } }],
    [encoded, { ...listing, variants: [{ file: 'other.gguf' }] }],
    [encoded, { ...listing, variants: [...listing.variants, { file: 'other.gguf' }] }],
  ]) {
    input.value = base + path; preview = value;
    await submit(dialog);
    assert.match(dialog.textContent, /did not return importable weights/);
    assert.doesNotMatch(dialog.textContent, /Target nodes|Review download|Start download/);
  }
  input.value = base + encoded; preview = listing;
  await submit(dialog);
  assert.equal(named(dialog, 'download_file').value, file);
});

test('registering with routing disabled confirms the saved cloud ID and opens provider settings', async t => {
  const source = { name: 'bedrock', is_cloud: true, enabled: false, connection_ready: true, discovery_supported: false };
  const id = 'us.example-family:0';
  const f = fixture(t, {
    data: async (path, options = {}) => {
      f.calls.push({ path, ...options });
      if (path === '/search?type=providers') return { results: [source] };
      assert.equal(path, '/deployments');
      assert.deepEqual(options.body, { model: id, registry: 'bedrock', provider: 'bedrock' });
      return { id: 'registration', status: 'completed', nodes: [{ node: 'coordinator' }] };
    },
    list: async () => [],
  });
  await deploymentForm(f.owner(), { provider: 'bedrock', is_cloud: true }, () => {}, source);
  assert.match(f.root.textContent, /Routing is disabled/);
  named(f.root, 'cloud_model_id').value = id;
  await submit(f.root);
  assert.match(f.root.textContent, /Registration saved\. Enable bedrock/);
  await click(f.root, 'Open provider settings');
  assert.deepEqual(f.routes.at(-1), ['providers', 'cloud/bedrock']);
});

test('available selection opens exact details and preserves the local node when handing off to Chat', async t => {
  const f = fixture(t, { list: async () => [model], data: async () => ({ model_info: { architecture: 'example' } }) });
  await models(f.p, modelKey(model));
  assert.match(f.root.textContent, /org\/model:Q4.*worker one/s);
  assert.match(find(f.root, item => item.tag === 'dialog').textContent, /Model information.*architectureexample.*Storage.*Delete model/s);
  await click(f.root, 'Chat'); assert.deepEqual(f.routes.at(-1), ['chat', 'engine/' + model.name, model.node]);
});

test('cloud model details use catalog declarations without unsupported local detail requests or storage facts', async t => {
  const cloud = { ...model, assigned_app: 'cloud-provider', node: 'coordinator', is_cloud: true,
    details: { wire_endpoints: ['chat_completions', 'messages'], context_length: 8192 } };
  const f = fixture(t, { list: async () => [cloud], data: async (path, options) => {
    f.calls.push({ path, ...options }); throw new Error('Cloud model detail is unavailable');
  } });
  await models(f.p, modelKey(cloud));
  assert.equal(f.calls.length, 0, 'cloud registration details need no local model-detail request');
  const panel = find(f.root, item => item.tag === 'dialog');
  assert.match(panel.textContent, /Providercloud-providerRegistration nodecoordinatorSourceorg\/modelSupported APIschat_completions, messages/s);
  assert.ok(panel.textContent.includes('Context length' + (8192).toLocaleString()));
  assert.match(panel.textContent, /configured cloud connection/);
  assert.doesNotMatch(panel.textContent, /Size|Quantization|Format|Storage|Model information|unavailable|Not reported/);
  await click(f.root, 'Try in Chat');
  assert.deepEqual(f.routes.at(-1), ['chat', 'cloud-provider/' + cloud.name, cloud.node]);
});

test('cloud details omit absent capabilities instead of inventing local placeholders', async t => {
  const cloud = { name: 'registered-model', assigned_app: 'cloud-provider', node: 'cloud', is_cloud: true };
  const f = fixture(t, { list: async () => [cloud] });
  await models(f.p, modelKey(cloud));
  const panel = find(f.root, item => item.tag === 'dialog');
  assert.doesNotMatch(panel.textContent, /Supported APIs|Context length|Source|Size|Quantization|Format|Not reported/);
  assert.equal(f.calls.length, 0);
});

test('local model details still request the exact copy and show native diagnostic errors', async t => {
  const f = fixture(t, { list: async () => [model], data: async (path, options) => {
    f.calls.push({ path, ...options }); throw new Error('Local daemon is unavailable');
  } });
  await models(f.p, modelKey(model));
  assert.equal(f.calls.length, 1);
  const query = new URL(f.calls[0].path, 'https://router.example');
  assert.equal(query.pathname, '/models/show');
  assert.deepEqual(Object.fromEntries(query.searchParams), { ...Object.fromEntries(modelQuery(model)), verbose: 'true' });
  const panel = find(f.root, item => item.tag === 'dialog');
  assert.match(panel.textContent, /Size.*Format.*Quantization.*Local daemon is unavailable.*Storage.*Delete model/s);
});

test('inference target qualifies the selected provider and only omits the cloud sentinel node', () => {
  assert.deepEqual(modelInferenceTarget({ name: 'openrouter/auto', assigned_app: 'openrouter', source_repo: 'openrouter', node: 'coordinator', is_cloud: true }),
    { model: 'openrouter/openrouter/auto', node: 'coordinator' });
  assert.deepEqual(modelInferenceTarget({ name: 'shared', assigned_app: 'provider-b', node: 'worker', is_cloud: true }), { model: 'provider-b/shared', node: 'worker' });
  assert.deepEqual(modelInferenceTarget({ name: 'provider-b/shared', assigned_app: 'provider-b', node: 'cloud', is_cloud: true }), { model: 'provider-b/shared', node: undefined });
});

test('same-name worker cloud model Chat and Test both target the selected provider and real node', async t => {
  const first = { ...model, name: 'shared', source_id: 'shared', assigned_app: 'provider-a', node: 'worker-cloud', is_cloud: true }, second = { ...first, assigned_app: 'provider-b' };
  const f = fixture(t, { origin: 'http://fixture', list: async () => [first, second], data: async () => ({}), inferenceFetch: async (url, options) => {
    f.calls.push({ url, ...options });
    return new Response('data: {"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n', { headers: { 'Content-Type': 'text/event-stream' } });
  } });
  await models(f.p, modelKey(second)); await click(f.root, 'Try in Chat');
  assert.deepEqual(f.routes.at(-1), ['chat', 'provider-b/shared', 'worker-cloud']);
  await click(f.root, 'Test model'); await click(f.root, 'Test chat'); await drain();
  assert.equal(JSON.parse(f.calls[0].body).model, 'provider-b/shared');
  assert.equal(new Headers(f.calls[0].headers).get('X-Node'), 'worker-cloud');
  const body = JSON.parse(f.calls[0].body);
  for (const key of ['max_tokens', 'max_completion_tokens', 'temperature', 'top_p']) assert.equal(key in body, false, key);
  assert.match(f.root.textContent, /OK/);
});

test('worker cloud model parameters retain the selected node-model scope', async t => {
  const selected = { ...model, assigned_app: 'provider-b', node: 'worker-cloud', is_cloud: true };
  const f = fixture(t, { list: async () => [selected], request: async path => {
    f.calls.push({ path }); return { parameters: {}, environment: {}, available_endpoints: [] };
  } });
  await models(f.p, modelKey(selected));
  await click(f.root, 'Parameters');
  const call = f.calls.find(value => value.path.includes('/parameters?'));
  assert.ok(call);
  const query = new URL(call.path, 'https://router.example').searchParams;
  assert.equal(query.get('scope'), 'node-model');
  assert.equal(query.get('node'), 'worker-cloud');
  assert.equal(query.get('model'), selected.name);
});

test('exact deletion shows HTTP-200 partial errors without reporting full success or replaying', async t => {
  let refreshes = 0;
  const f = fixture(t, { data: async (path, options) => { f.calls.push({ path, ...options }); return { deleted: 0, errors: ['Model is still in use on worker one'] }; } });
  await deleteModel(f.owner(), model, async () => { refreshes++; });
  assert.deepEqual(f.calls[0].body, { models: [modelIdentity(model)] });
  assert.match(f.root.textContent, /0 model copies deleted.*still in use/s);
  await click(f.root, 'Refresh inventory');
  assert.equal(f.calls.length, 1); assert.equal(refreshes, 2);
});

test('same-name model selection and deletion retain the selected physical source', async t => {
  const first = { ...model, name: 'shared', source_id: 'org/a' }, second = { ...first, source_id: 'org/b' };
  let records = [first, second];
  const confirmations = [];
  const f = fixture(t, { list: async () => records, data: async (path, options = {}) => {
    f.calls.push({ path, ...options });
    if (options.method === 'DELETE') { records = [first]; return { deleted: 1 }; }
    return { model_info: { source: second.source_id } };
  } });
  globalThis.confirm = question => { confirmations.push(question); return true; };
  await models(f.p, modelKey(second));
  assert.notEqual(modelKey(first), modelKey(second));
  const rows = walk(f.root).filter(item => item.getAttribute('data-selection'));
  assert.deepEqual(rows.map(item => item.getAttribute('data-selection')), [modelKey(first), modelKey(second)]);
  assert.match(rows[0].textContent, /org\/a/); assert.match(rows[1].textContent, /org\/b/);
  const dialog = find(f.root, item => item.tag === 'dialog');
  assert.match(dialog.textContent, /Sourceorg\/b/); assert.doesNotMatch(dialog.textContent, /org\/a/);
  const query = new URL('http://fixture' + f.calls[0].path).searchParams;
  assert.equal(query.get('model'), 'shared'); assert.equal(query.get('source_id'), 'org/b');
  await click(f.root, 'Chat'); assert.deepEqual(f.routes.at(-1), ['chat', 'engine/shared', second.node]);
  await click(f.root, 'Delete model');
  assert.match(confirmations[0], /source: org\/b/);
  assert.deepEqual(f.calls.find(call => call.method === 'DELETE').body, { models: [modelIdentity(second)] });
  assert.match(dialog.textContent, /Sourceorg\/b.*1 model copies deleted/s);
  assert.deepEqual(records, [first]);
});

test('a source-less old selection never falls back to a same-name physical source', async t => {
  const first = { ...model, name: 'shared', source_id: 'org/a' }, second = { ...first, source_id: 'org/b' };
  const f = fixture(t, { list: async () => [first, second] });
  await models(f.p, modelKey({ ...first, source_id: undefined }));
  assert.match(f.root.textContent, /This exact model is not in the current inventory/);
  assert.equal(walk(f.root).some(item => item.tag === 'button' && item.textContent === 'Delete model'), false);
  assert.equal(f.calls.length, 0);
});

test('cloud model removal uses exact batch registration identity without filesystem deletion wording', async t => {
  const cloud = { name: 'cloud-model', node: 'cloud', assigned_app: 'cloud-provider', source_repo: 'cloud-provider', source_id: 'org/cloud-model', is_cloud: true };
  const confirmations = [];
  const f = fixture(t, { list: async () => [cloud], data: async (path, options = {}) => { f.calls.push({ path, ...options }); return options.method === 'DELETE' ? { deleted: 1 } : {}; } });
  globalThis.confirm = question => { confirmations.push(question); return true; };
  await models(f.p, modelKey(cloud));
  assert.match(f.root.textContent, /Model registration/);
  await click(f.root, 'Remove cloud model');
  assert.equal(f.calls.find(call => call.method === 'DELETE').path, '/models');
  assert.deepEqual(f.calls.find(call => call.method === 'DELETE').body, { models: [modelIdentity(cloud)] });
  assert.match(confirmations[0], /Remove the registration.*cloud-provider.*source: org\/cloud-model/s);
  assert.doesNotMatch(confirmations[0], /files|copy|storage/i);
  assert.match(f.root.textContent, /1 model registrations removed/);
  assert.doesNotMatch(f.root.textContent, /stored files|model copies deleted/);
});

test('late available model details cannot replace another panel view', async t => {
  let resolve; const waiting = new Promise(done => { resolve = done; });
  const f = fixture(t, { list: async () => [model], data: () => waiting });
  const pending = models(f.p, modelKey(model)); await drain();
  await click(f.root, 'Test model');
  resolve({ model_info: { stale: 'OLD PANEL' } }); await pending;
  assert.doesNotMatch(f.root.textContent, /OLD PANEL/); assert.match(f.root.textContent, /Test chat/);
});

const cloudDiscovery = { provider: 'cloud-fixture', api_id: 'remote-model', display_name: 'Remote model', is_cloud: true };
const cloudRegistration = { name: cloudDiscovery.api_id, assigned_app: cloudDiscovery.provider, source_repo: cloudDiscovery.provider, node: 'coordinator', is_cloud: true };
const cloudDeployment = { id: 'registration-1', model: cloudDiscovery.api_id, registry: cloudDiscovery.provider, status: 'completed', nodes: [{ node: cloudRegistration.node, status: 'completed' }] };

test('cloud discovery adds directly, reads back the exact registration and opens Available with Try in Chat', async t => {
  const f = fixture(t, { data: async (path, options = {}) => {
    f.calls.push({ path, ...options });
    if (path.startsWith('/models/card/')) return { discovery: cloudDiscovery };
    if (path === '/deployments') return cloudDeployment;
    return {};
  }, list: async (path, options = {}) => {
    f.calls.push({ path, ...options });
    return [{ ...cloudRegistration, assigned_app: 'other-provider' }, { ...cloudRegistration, node: 'worker' }, cloudRegistration];
  } });
  f.p.computeNode = 'worker'; f.p.computeProvider = 'local-engine';
  await discoveryDetails(f.owner(), { provider: cloudDiscovery.provider, api_id: cloudDiscovery.api_id });
  await click(f.root, 'Add cloud model');
  assert.doesNotMatch(f.root.textContent, /Review download|Target nodes|Local provider|Weights variant|Restart affected/);
  assert.equal(button(f.root, 'Add cloud model').getAttribute('hidden'), undefined);
  assert.equal(walk(f.root).filter(item => ['input', 'select'].includes(item.tag)).length, 0);
  await submit(f.root);
  const write = f.calls.find(call => call.method === 'POST');
  assert.equal(write.path, '/deployments');
  assert.deepEqual(write.body, { model: cloudDiscovery.api_id, registry: cloudDiscovery.provider, provider: cloudDiscovery.provider });
  assert.ok(write.idempotencyKey); assert.ok(write.signal);
  const read = f.calls.find(call => call.path.startsWith('/models?'));
  assert.deepEqual(Object.fromEntries(new URL(read.path, 'https://router.example').searchParams), { model: cloudDiscovery.api_id, provider: cloudDiscovery.provider, registry: cloudDiscovery.provider, node: 'coordinator' });
  assert.deepEqual(f.routes.at(-1), ['models', modelKey(cloudRegistration), 'available', '', '']);
  f.root.replaceChildren();
  delete f.p.computeNode; delete f.p.computeProvider;
  await models(f.p, f.routes.at(-1)[1], 'available');
  await click(f.root, 'Try in Chat');
  assert.deepEqual(f.routes.at(-1), ['chat', cloudDiscovery.provider + '/' + cloudDiscovery.api_id, 'coordinator']);
  assert.equal(f.calls.filter(call => call.method === 'POST').length, 1);
});

test('cloud Add respects protected permissions without issuing a deployment', async t => {
  const f = fixture(t, { canChange: () => false });
  await deploymentForm(f.owner(), cloudDiscovery, () => {});
  await submit(f.root);
  assert.equal(f.calls.length, 0); assert.equal(f.routes.length, 0);
});

test('pending and interrupted cloud Add cannot be submitted twice or shown as a download', async t => {
  let reject;
  const f = fixture(t, { data: async (path, options) => {
    f.calls.push({ path, ...options });
    return new Promise((_, fail) => { reject = fail; });
  } });
  await deploymentForm(f.owner(), cloudDiscovery, () => {});
  const form = find(f.root, item => item.tag === 'form');
  await submit(f.root); await submit(f.root);
  assert.equal(f.calls.length, 1);
  reject(Object.assign(new Error('Outcome unknown'), { uncertain: true })); await drain();
  assert.match(f.root.textContent, /Outcome unknown.*Do not resubmit automatically/s);
  assert.doesNotMatch(f.root.textContent, /[Dd]ownload|[Vv]ariant|[Tt]arget nodes/);
  form.dispatchEvent(new Event('submit', { cancelable: true })); await drain();
  assert.equal(f.calls.length, 1);
  assert.equal(walk(f.root).some(item => item.tag === 'form'), false);
  await click(f.root, 'Inspect Available models');
  assert.deepEqual(f.routes.at(-1), ['models', undefined, 'available', '', '']);
});

test('cloud Add never substitutes a different provider or node after completed registration', async t => {
  const f = fixture(t, { data: async () => cloudDeployment, list: async () => [{ ...cloudRegistration, node: 'worker' }, { ...cloudRegistration, assigned_app: 'other-provider' }] });
  await deploymentForm(f.owner(), cloudDiscovery, () => {}); await submit(f.root);
  assert.match(f.root.textContent, /model was added.*exact cloud model registration was not returned/s);
  assert.equal(f.routes.length, 0);
  assert.equal(walk(f.root).some(item => item.textContent === 'Try in Chat'), false);
});

test('a skipped cloud registration stays on its receipt even when a previous registration exists', async t => {
  const result = { ...cloudDeployment, nodes_skipped: 1, message: 'All nodes skipped', nodes: [{ node: cloudRegistration.node, status: 'skipped' }] };
  const f = fixture(t, { data: async () => result, list: async () => [cloudRegistration] });
  await deploymentForm(f.owner(), cloudDiscovery, () => {}); await submit(f.root);
  assert.match(f.root.textContent, /Registration statusskipped.*All nodes skipped/s);
  assert.equal(f.routes.length, 0);
});

test('failed cloud registration reports server failure without catalog success or a repeated write', async t => {
  const f = fixture(t, { data: async (path, options) => { f.calls.push({ path, ...options }); return { ...cloudDeployment, status: 'failed', message: 'Registration failed', nodes: [{ node: 'coordinator', status: 'failed', error: 'Provider is disabled' }] }; } });
  await deploymentForm(f.owner(), cloudDiscovery, () => {}); await submit(f.root);
  assert.match(f.root.textContent, /Registration failed.*Provider is disabled/s);
  assert.equal(f.calls.length, 1); assert.equal(f.routes.length, 0);
});

function downloadFixture(t, mutation, readback) {
  const f = fixture(t, {
    list: async () => ['worker one', 'unknown', 'offline', 'disabled', 'incompatible', 'older'].map(name => ({
      name, health_status: name === 'offline' ? 'down' : 'healthy',
      providers: [{ key: 'engine', state: name === 'disabled' ? 'dormant' : 'live', version: name === 'older' ? '0' : undefined }],
    })),
    data: async (path, options = {}) => {
      f.calls.push({ path, ...options });
      if (options.method === 'POST') return mutation(path, options);
      if (path.startsWith('/providers/engine/status')) {
        assert.equal(new URL(path, 'http://fixture').searchParams.get('node'), 'unknown');
        return { installed: true };
      }
      if (path.startsWith('/providers/engine/environment')) {
        const q = new URL(path, 'http://fixture').searchParams;
        assert.equal(q.get('runtime'), 'mlx-vlm');
        assert.ok(['unknown', 'older'].includes(q.get('node')));
        return { installed: true, provider: 'engine', runtime: 'mlx-vlm', installed_manifest: { version: q.get('node') === 'older' ? '0' : '1' } };
      }
      if (path.startsWith('/registries/')) return { model_id: discovery.api_id, architecture: 'repository-hint', compatibility: gguf, variants: [{ file: 'search-sample.gguf', architecture: 'llama' }, { file: 'weights-Q4-00001-of-00002.gguf', architecture: 'qwen2', quantization: 'Q4', shards: 2, size_human: '2 GiB' }, { file: 'unsupported.gguf' }], features: [{ feature: 'vision', file: 'projector.gguf', size_human: '1 GiB' }] };
      if (path.startsWith('/deployments/')) return readback || { id: 'download-1', model: discovery.api_id, status: 'completed', nodes: [{ node: 'unknown', status: 'completed' }] };
      return {};
    },
    request: async path => {
      f.calls.push({ path });
      return { data: [], metadata: { assessments: [
        { node: 'worker one', provider: 'engine', status: 'no_fit', reason: 'insufficient memory' },
        { node: 'unknown', provider: 'engine', status: 'unknown' },
        { node: 'offline', provider: 'engine', status: 'fit' },
        { node: 'disabled', provider: 'engine', status: 'fit' },
        { node: 'incompatible', provider: 'engine', status: 'unknown', unknown_cause: 'provider_not_eligible' },
        { node: 'older', provider: 'engine', status: 'fit' },
      ] } };
    },
  });
  return f;
}
async function chooseDownload(f) {
  await deploymentForm(f.owner(), { ...discovery, compatibility: { ...gguf, files: ['search-sample.gguf'] } }, () => {});
  assert.match(f.root.textContent, /Inference providerengine/);
  assert.equal(walk(f.root).some(node => node.getAttribute('name') === 'download_provider'), false);
  const variants = new URL(f.calls[0].path, 'http://fixture');
  assert.deepEqual(Object.fromEntries(variants.searchParams), { engine: 'engine', revision: gguf.revision, id: discovery.api_id });
  assert.equal(f.calls[0].timeoutMs, 60000);
  const nodeChoices = () => walk(f.root).filter(item => item.getAttribute('name')?.startsWith('node_')).map(item => item.getAttribute('name'));
  assert.deepEqual(nodeChoices(), []);
  const file = named(f.root, 'download_file');
  assert.deepEqual(file.children.map(option => option.value), ['', ...gguf.files]);
  file.value = 'weights-Q4-00001-of-00002.gguf'; file.dispatchEvent(new Event('change')); await drain();
  assert.deepEqual(nodeChoices(), ['node_unknown']);
  const query = new URL(f.calls.find(call => call.path.includes('/nodes/compatible')).path, 'http://fixture').searchParams;
  assert.equal(query.get('format'), 'gguf');
  assert.equal(query.get('architecture'), 'qwen2');
  named(f.root, 'node_unknown').checked = true;
  named(f.root, 'feature_vision').checked = true;
  await click(f.root, 'Review download');
}

test('a saved registry link requires a provider and the scoped card must carry its own matching evidence', async t => {
  const f = fixture(t, { data: async (path, options) => {
    f.calls.push({ path, ...options });
    if (path === '/search?type=providers') return { results: [{ name: 'huggingface' }, { name: 'engine', registry: 'huggingface' }] };
    if (path.startsWith('/models/card/')) return { discovery };
    return { results: [{ discovery }, { discovery: { ...discovery, compatibility: { ...gguf, engine: 'another' } } }, { discovery: { ...discovery, compatibility: gguf } }] };
  } });
  await discoverModels(f.p, discoveryKey(discovery));
  assert.equal(named(f.root, 'discovery_query').value, discovery.api_id);
  assert.equal(f.calls.length, 1);
  const provider = named(f.root, 'discovery_provider');
  assert.equal(walk(provider).some(option => option.value === 'huggingface'), false);
  provider.value = 'engine'; provider.dispatchEvent(new Event('change')); await drain();
  assert.equal(named(f.root, 'discovery_query').placeholder, 'Search Hugging Face');
  assert.match(f.root.textContent, /Hugging Face/);
  assert.equal(walk(f.root).filter(node => node.getAttribute('data-selection')).length, 1);
  const selected = { ...discovery, compatibility: gguf };
  await discoveryDetails(f.owner(), discoveryIdentity(discoveryKey(selected)), { discovery: selected });
  assert.equal(f.calls.at(-1).path, '/models/card/engine/org/model?revision=' + gguf.revision);
  assert.equal(f.calls.at(-1).timeoutMs, 60000);
  assert.match(f.root.textContent, /could not verify/);
  assert.equal(walk(f.root).some(node => node.tag === 'button' && node.textContent === 'Download'), false);
});

test('vLLM, llama.cpp and Strata keep their provider scope while browsing Hugging Face', async t => {
  const sources = ['vllm', 'llamacpp', 'strata'].map(name => ({ name, registry: 'huggingface',
    weight_format: name === 'vllm' ? 'safetensors' : 'gguf', ...(name === 'strata' ? { browse_query: 'Qwen3.8-Flash-Next' } : {}) }));
  const f = fixture(t, { data: async path => {
    f.calls.push(path);
    if (path === '/search?type=providers') return { results: sources };
    const query = new URL(path, 'https://router.example').searchParams;
    const chosen = query.get('provider');
    const source = sources.find(item => item.name === chosen);
    assert.ok(source);
    const compatibility = { ...gguf, engine: chosen, runtime: chosen, format: source.weight_format,
      files: source.weight_format === 'gguf' ? gguf.files : [] };
    const cursor = query.get('cursor');
    const models = cursor ? ['Model on the next page'] :
      [`Model for ${chosen}`, ...Array.from({ length: 29 }, (_, index) => `Model ${index + 2}`)];
    return { results: models.map((display_name, index) => ({ discovery: { ...discovery, api_id: `org/model-${cursor || index}`, display_name, compatibility } })),
      pagination: cursor ? {} : { has_next: true, cursor: { next: 'more+/=' } } };
  } });
  await discoverModels(f.p);
  const provider = named(f.root, 'discovery_provider');
  for (const source of sources) {
    provider.value = source.name;
    provider.dispatchEvent(new Event('change')); await drain();
    assert.match(f.root.textContent, /Hugging Face/);
    assert.match(f.root.textContent, /30 models on this page/);
    assert.ok(f.root.textContent.includes(`Model for ${source.name}`));
    assert.equal(new URL(f.calls.at(-1), 'https://router.example').searchParams.get('provider'), source.name);
    await click(f.root, 'Next');
    const next = new URL(f.calls.at(-1), 'https://router.example').searchParams;
    assert.equal(next.get('provider'), source.name);
    assert.equal(next.get('cursor'), 'more+/=');
    assert.match(f.root.textContent, /Model on the next page/);
  }
  assert.match(f.root.textContent, /Browse starts with Qwen3\.8-Flash-Next/);
  named(f.root, 'discovery_query').value = 'Qwen4';
  await submit(f.root);
  const query = new URL(f.calls.at(-1), 'https://router.example').searchParams;
  assert.equal(query.get('provider'), 'strata');
  assert.equal(query.get('q'), 'Qwen4');
});

test('restoring the visible catalog cancels a pending sort', async t => {
  let choose, snapshot, finish, pending;
  const row = name => ({ discovery: { ...discovery, display_name: name, compatibility: gguf } });
  const f = fixture(t, { data: async (path, { signal }) => {
    if (path === '/search?type=providers') return { results: [{ name: 'engine', registry: 'huggingface', sort_options: ['downloads', 'likes'] }] };
    if (new URL(path, 'http://fixture').searchParams.get('sort') === 'likes') {
      pending = signal;
      return new Promise(resolve => { finish = resolve; });
    }
    return { results: [row('original')] };
  } });
  f.p.handleSelection = (select, _matches, save) => { choose = select; snapshot = save; };
  await discoverModels(f.p);
  const provider = named(f.root, 'discovery_provider');
  provider.value = 'engine'; provider.dispatchEvent(new Event('change')); await drain();
  const saved = snapshot();
  const sort = named(f.root, 'discovery_sort');
  sort.value = 'likes'; sort.dispatchEvent(new Event('change')); await drain();
  await choose(undefined, 'discover', saved);
  finish({ results: [row('late')] }); await drain();
  assert.equal(pending.aborted, true);
  assert.equal(sort.value, saved.sort);
  assert.ok(walk(f.root).some(node => node.getAttribute('aria-label') === 'original'));
});

test('leaving a pending history restore preserves its cursor and unsubmitted text', async t => {
  let choose, snapshot, finish;
  const f = fixture(t, { data: async path => {
    if (path === '/search?type=providers') return { results: [
      { name: 'engine', registry: 'huggingface' }, { name: 'azure', is_cloud: true, discovery_available: false },
    ] };
    return new Promise(resolve => { finish = resolve; });
  } });
  f.p.handleSelection = (select, _matches, save) => { choose = select; snapshot = save; };
  await discoverModels(f.p);
  const saved = { ...snapshot(), provider: 'engine', query: 'draft', activeQuery: { provider: 'engine', query: 'original' },
    pages: [{}, { cursor: 'page2' }] };
  const pending = choose(undefined, 'discover', saved);
  const leaving = snapshot();
  await choose(undefined, 'discover', { ...saved, provider: 'azure', activeQuery: undefined, pages: [{}] });
  finish({ results: [] }); await pending;
  assert.deepEqual(leaving, saved);
  assert.equal(snapshot().provider, 'azure');
});

test('a partial Hugging Face page displays the coordinator warning and waits for Next', async t => {
  const compatibility = { ...gguf, engine: 'vllm', runtime: 'vllm', format: 'safetensors', files: [] };
  const record = name => ({ discovery: { ...discovery, api_id: 'org/' + name, display_name: name, compatibility } });
  const f = fixture(t, { data: async path => {
    if (path === '/search?type=providers') return { results: [{ name: 'vllm', registry: 'huggingface' }] };
    const cursor = new URL(path, 'http://fixture').searchParams.get('cursor');
    f.calls.push(cursor);
    if (!cursor) return { results: [record('first')], pagination: { has_next: true, cursor: { next: 'resume' } },
      warning: { code: 'registry_rate_limited', detail: 'Hugging Face is rate limiting discovery. Try again in 1m.', retry_after_seconds: 60 } };
    return { results: [record('next')] };
  } });
  await discoverModels(f.p);
  const provider = named(f.root, 'discovery_provider');
  provider.value = 'vllm'; provider.dispatchEvent(new Event('change')); await drain();
  assert.deepEqual(f.calls, [null]);
  assert.match(f.root.textContent, /1 model on this page/);
  assert.match(f.root.textContent, /Try again in 1m/);
  await click(f.root, 'Next');
  assert.deepEqual(f.calls, [null, 'resume']);
  assert.ok(walk(f.root).some(row => row.getAttribute('aria-label') === 'next'));
});

test('a verified whole checkpoint retains provider, format and revision through download', async t => {
  const f = downloadFixture(t, async () => ({ id: 'download-1' }));
  const compatibility = { ...gguf, runtime: 'mlx-vlm', required_feature: 'vision', files: [], format: 'safetensors' };
  await deploymentForm(f.owner(), { ...discovery, compatibility }, () => {});
  assert.equal(walk(f.root).some(item => item.getAttribute('name') === 'download_file'), false);
  assert.match(f.root.textContent, /Complete safetensors checkpoint/);
  assert.equal(f.calls.some(call => call.path.startsWith('/registries/')), false);
  named(f.root, 'node_unknown').checked = true;
  await click(f.root, 'Review download');
  assert.match(f.root.textContent, /Required runtimemlx-vlm 1/);
  assert.match(f.root.textContent, /Feature enabled for this downloadvision/);
  await submit(f.root);
  assert.deepEqual(f.calls.find(call => call.method === 'POST').body, { model: discovery.api_id, provider: 'engine', registry: 'huggingface',
    nodes: ['unknown'], format: 'safetensors', discovery_revision: compatibility.revision });
});

test('download preserves explicit unknown-capacity node, grouped variant and optional feature selection', async t => {
  const f = downloadFixture(t, async () => ({ id: 'download-1', model: discovery.api_id, status: 'downloading', nodes: [{ node: 'unknown', status: 'downloading' }] }));
  await chooseDownload(f);
  assert.match(f.root.textContent, /unknown.*Memory fit has not been measured/s);
  assert.match(f.root.textContent, /2 shards/);
  await submit(f.root);
  const write = f.calls.find(call => call.method === 'POST');
  assert.deepEqual(write.body, { model: 'org/model', registry: 'huggingface', provider: 'engine', discovery_revision: gguf.revision, nodes: ['unknown'], file: 'weights-Q4-00001-of-00002.gguf', format: 'gguf', features: ['vision'] });
  assert.match(f.root.textContent, /download-1/); assert.match(f.root.textContent, /completed/);
});

test('an interrupted deployment submission leaves only inspection, never a second submit', async t => {
  const f = downloadFixture(t, async () => { throw Object.assign(new Error('Outcome unknown'), { uncertain: true }); });
  await chooseDownload(f); await submit(f.root);
  assert.match(f.root.textContent, /Outcome unknown.*Do not resubmit automatically/s);
  assert.equal(walk(f.root).some(item => item.tag === 'form'), false);
  await click(f.root, 'Inspect Downloads');
  assert.equal(f.calls.filter(call => call.method === 'POST').length, 1);
  assert.deepEqual(f.routes.at(-1), ['workloads', undefined, 'downloads']);
});

test('a download accepted with a worker refusal shows its cause and the other worker’s job', async t => {
  const result = { id: 'download-1', model: discovery.api_id, status: 'downloading', nodes: [
    { node: 'worker-old', status: 'failed', error: 'Runtime release mismatch' }, { node: 'worker-new', status: 'downloading', job_id: 'job-78' },
  ] };
  const f = downloadFixture(t, async () => result, result);
  await chooseDownload(f); await submit(f.root);
  assert.match(f.root.textContent, /download-1.*worker-old.*failed.*Runtime release mismatch.*worker-new/s);
  await click(f.root, 'View job');
  assert.deepEqual(f.routes.at(-1), ['workloads', workloadKey('job', 'worker-new', 'job-78'), 'jobs']);
});

test('node cancellation uses exact deployment/node and only refreshes after an uncertain response', async t => {
  const record = { id: 'a/b', model: 'model', status: 'downloading', nodes: [{ node: 'worker one', status: 'downloading', progress: 10 }] };
  const f = fixture(t, { data: async path => { f.calls.push({ path }); return record; }, request: async (path, options) => { f.calls.push({ path, ...options }); throw Object.assign(new Error('cancel interrupted'), { uncertain: true }); } });
  await inspectDeployment(f.owner(), record.id, record);
  await click(f.root, 'Cancel on this node');
  assert.equal(f.calls.find(call => call.method === 'DELETE').path, '/zzrouter/v1/deployments/a%2Fb/nodes/worker%20one');
  assert.match(f.root.textContent, /cancel interrupted/);
  await click(f.root, 'Refresh');
  assert.equal(f.calls.filter(call => call.method === 'DELETE').length, 1);
});

test('accepted install options retain plan binding and explicit empty component selection', () => {
  assert.deepEqual(acceptedInstallOptions(plan, { force: true }), { expected_plan_id: 'reviewed-1', version: 'v2', runtime: 'engine-runtime', action: 'install', force: true, components: [] });
});

test('install review displays the planner script verbatim without inferring export rules', async t => {
  const script = "#!/bin/sh\nset -e\n\nsh -c 'server-owned command'\n";
  const f = fixture(t);
  await installReview(f.owner(), entry, model.node, { ...plan, script_export: { script } }, {}, () => {});
  assert.equal(find(f.root, item => item.tag === 'pre' && item.textContent === script).textContent, script);
});

test('install review preserves export refusals, treats older nodes as unavailable and hides private context', async t => {
  const f = fixture(t);
  for (const script_export of [undefined, { reason: 'Step 0 requires managed execution.' }]) {
    await installReview(f.owner(), entry, model.node, { ...plan, script_export, platform: { os: 'linux' },
      steps: [{ step: 0, command: 'install component', working_dir: '/managed/strata', env: { TOKEN: 'private-value' }, stdin: 'private-stdin' }] }, {}, () => {});
    assert.match(f.root.textContent, script_export ? /Step 0 requires managed execution/ : /This node did not provide a command script/);
    assert.match(f.root.textContent, /Working directory\/managed\/strata/);
    assert.doesNotMatch(f.root.textContent, /Reported command script|Complete command script|private-value|private-stdin/);
  }
});

test('install form uses server-declared runtimes and optional components, then reviews without installing', async t => {
  const f = fixture(t, { request: async () => ({ diagnostics: { runtimes: { engine: {}, 'engine-runtime': {} } } }), data: async (path, options = {}) => {
    f.calls.push({ path, ...options });
    if (path.includes('/environment')) return { desired_install: { recipe: { components: { vision: { description: 'Vision library' } } } }, installed_manifest: { selected_components: ['vision'] } };
    if (path.includes('/preflight')) return { all_ok: false, results: [{ check: 'GPU', passed: false, message: 'Missing driver', hint: 'Install host driver' }] };
    return plan;
  } });
  await installProvider(f.owner(), entry, model.node, () => {});
  assert.match(named(f.root, 'install_runtime').textContent, /engine-runtime/);
  await click(f.root, 'Check prerequisites'); assert.match(f.root.textContent, /Missing driver.*Install host driver/s);
  const runtime = named(f.root, 'install_runtime'); runtime.value = 'engine-runtime'; runtime.dispatchEvent(new Event('change')); await drain();
  const component = named(f.root, 'component_vision'); component.checked = false; component.dispatchEvent(new Event('change'));
  named(f.root, 'install_version').value = 'v2'; named(f.root, 'install_force').checked = true;
  await submit(f.root);
  const preview = f.calls.find(call => call.path.includes('/install/plan'));
  assert.deepEqual(preview.body, { version: 'v2', runtime: 'engine-runtime', force: true, components: [] });
  assert.equal(preview.effectful, false); assert.equal(named(f.root, 'copy-value').value, 'reviewed-1');
  assert.equal(f.calls.some(call => call.method && !call.effectful && !call.path.includes('/plan') && !call.path.includes('/preflight')), false);
});

test('install verification uses distinct endpoint contracts and preserves unverifiable evidence', async t => {
  const f = fixture(t, { data: async (path, options) => { f.calls.push({ path, ...options }); return path.includes('verify-step') ? { step: 0, passed: true, unverifiable: true, message: 'No retained evidence' } : { all_ok: false, steps: [{ step: 0, passed: false, message: 'missing' }] }; } });
  await installReview(f.owner(), entry, model.node, plan, { force: true }, () => {});
  await click(f.root, 'Verify installation');
  assert.deepEqual(f.calls[0].body, { runtime: 'engine-runtime', version: 'v2' });
  await click(f.root, 'Verify step');
  assert.deepEqual(f.calls[1].body, { ...acceptedInstallOptions(plan, { force: true }), step: 0 });
  assert.match(f.root.textContent, /Not verifiable.*No retained evidence/s);
});

test('step execution retains accepted node/job and cannot return to plan until a terminal observation', async t => {
  let terminal = false;
  const f = fixture(t, { data: async (path, options = {}) => {
    f.calls.push({ path, ...options });
    return options.method ? { accepted: true, node: 'accepted node', job_id: 'job/a' } : { phase: terminal ? 'done' : 'running', job_id: 'job/a', epoch: 'same', seq: terminal ? 2 : 1 };
  } });
  await installReview(f.owner(), entry, model.node, plan, { force: true }, () => {});
  await click(f.root, 'Run this step');
  assert.deepEqual(f.calls[0].body, { ...acceptedInstallOptions(plan, { force: true }), step: 0 });
  assert.equal(f.calls[1].path, '/jobs/job%2Fa?node=accepted%20node');
  assert.equal(button(f.root, 'Return to reviewed plan').disabled, true);
  await click(f.root, 'Return to reviewed plan');
  assert.equal(f.calls.filter(call => call.method).length, 1);
  terminal = true; await click(f.root, 'Refresh');
  assert.equal(button(f.root, 'Return to reviewed plan').disabled, false);
  assert.match(f.root.textContent, /Inspect the provider after completion to confirm readiness/);
  assert.equal(f.calls.filter(call => call.method).length, 1);
});

test('provider jobs use workload cancellation and missing-job recovery on the accepted node', async t => {
  let missing = false, cancelled = false, resumed = 0, canLeave = true;
  const f = fixture(t, {
    canLeave: () => canLeave,
    data: async (path, options = {}) => {
      f.calls.push({ path, ...options });
      if (options.method) return { accepted: true, node: 'accepted node', job_id: 'job/a' };
      if (missing) throw Object.assign(new Error('Not retained'), { status: 404 });
      return { job_id: 'job/a', kind: 'install', phase: cancelled ? 'failed' : 'running', epoch: 'epoch', seq: cancelled ? 2 : 1 };
    },
    request: async (path, options) => { f.calls.push({ path, ...options }); cancelled = true; return { accepted: true }; },
  });
  await providerOperation(f.owner(), entry, model.node, { label: 'Install provider' }, () => {}, () => { resumed++; });
  const syncActivity = () => {
    for (const control of f.root.querySelectorAll('[data-leave-view]')) control.disabled = !f.p.api.canLeave();
  };
  syncActivity();
  assert.equal(button(f.root, 'Return to reviewed plan').disabled, true);
  await click(f.root, 'Return to reviewed plan'); assert.equal(resumed, 0);
  await click(f.root, 'Pause updates');
  assert.equal(button(f.root, 'Resume updates').getAttribute('aria-pressed'), 'true');
  await click(f.root, 'Cancel job');
  const cancellation = f.calls.find(call => call.method === 'DELETE');
  assert.equal(cancellation.path, '/zzrouter/v1/jobs/job%2Fa?node=accepted%20node');
  assert.equal(button(f.root, 'Return to reviewed plan').disabled, false);
  canLeave = false; syncActivity();
  await click(f.root, 'Return to reviewed plan'); assert.equal(resumed, 0);
  canLeave = true; syncActivity();
  await click(f.root, 'Return to reviewed plan'); assert.equal(resumed, 1);
  missing = true; await click(f.root, 'Refresh');
  syncActivity();
  assert.equal(button(f.root, 'Return to reviewed plan').disabled, true);
  await click(f.root, 'Return to reviewed plan'); assert.equal(resumed, 1);
  assert.equal(button(f.root, 'Cancel job').disabled, true);
  assert.match(f.root.textContent, /outcome is unavailable/);
  assert.equal(f.calls.filter(call => call.method === 'POST').length, 1);
});

test('failed provider operation retains its identity and exposes only read recovery', async t => {
  const f = fixture(t, { data: async (path, options) => { f.calls.push({ path, ...options }); throw Object.assign(new Error('upgrade reply lost'), { uncertain: true }); } });
  await providerOperation(f.owner(), entry, model.node, { label: 'Upgrade provider', suffix: '/upgrade', body: { version: 'v2' } }, () => {});
  assert.match(f.root.textContent, /Requested nodeworker one.*upgrade reply lost/s);
  await click(f.root, 'Inspect node jobs');
  assert.deepEqual(f.routes.at(-1), ['workloads', 'node/worker%20one/', 'jobs']);
  assert.equal(f.calls.length, 1);
});

test('service reads and mutation acceptance use the raw response contract', async t => {
  const f = fixture(t, { request: async (path, options = {}) => { f.calls.push({ path, ...options }); return options.method ? { job_id: 'service-job', node: model.node } : { managed: true, running: false, healthy: false, supervisor: 'zzRouter' }; }, data: async path => { f.calls.push({ path }); return { job_id: 'service-job', phase: 'done' }; } });
  await providerService(f.owner(), entry, model.node, () => {});
  await click(f.root, 'Start service');
  assert.equal(f.calls[0].path, '/zzrouter/v1/providers/engine/service/status?node=worker%20one');
  assert.equal(f.calls[1].path, '/zzrouter/v1/providers/engine/service/start?node=worker%20one');
  assert.equal(f.calls[2].path, '/jobs/service-job?node=worker%20one');
});

test('remote Ollama credentials clear on uncertain create, and inspect never replays the create', async t => {
  const f = fixture(t, { data: async (path, options) => { f.calls.push({ path, ...options }); throw Object.assign(new Error('connection reply lost'), { uncertain: true }); } });
  let inspected = 0; remoteOllama(f.owner(), () => { inspected++; });
  named(f.root, 'remote_name').value = 'remote'; named(f.root, 'remote_endpoint').value = 'http://example.test:11434';
  const token = named(f.root, 'remote_token'); token.value = 'synthetic';
  await submit(f.root);
  assert.equal(token.value, ''); assert.deepEqual(f.calls[0].body, { type: 'ollama-connect', name: 'remote', endpoint: 'http://example.test:11434', token: 'synthetic' });
  await click(f.root, 'Inspect providers'); assert.equal(inspected, 1); assert.equal(f.calls.length, 1);
});

test('version pin is coordinator-scoped while upgrade remains exact-node scoped', async t => {
  const f = fixture(t, { data: async (path, options = {}) => { f.calls.push({ path, ...options }); return { pinned: 'v1', nodes: [] }; } });
  await providerVersions(f.owner(), entry, model.node, () => {});
  named(f.root, 'provider_pin').value = 'v2'; await submit(f.root);
  const write = f.calls.find(call => call.method === 'PATCH');
  assert.equal(write.path, '/providers/engine'); assert.deepEqual(write.body, { pinned_version: 'v2' });
  named(f.root, 'upgrade_version').value = ''; await click(f.root, 'Review upgrade');
  const upgrade = f.calls.find(call => call.method === 'POST');
  assert.equal(upgrade.path, '/providers/engine/upgrade?node=worker%20one'); assert.deepEqual(upgrade.body, { version: '' });
});

for (const kind of ['connection', 'version pin']) {
  for (const uncertain of [false, true]) {
    test(`${kind} ${uncertain ? 'blocks an uncertain write' : 'recovers from a definite refusal'}`, async t => {
      let writes = 0;
      const f = fixture(t, { data: async (_path, options = {}) => {
        if (!options.method) return { pinned: 'v1', nodes: [] };
        writes++;
        throw Object.assign(new Error('Synthetic refusal'), { status: uncertain ? 503 : 400, uncertain });
      } });
      if (kind === 'connection') {
        remoteOllama(f.owner(), () => {});
        named(f.root, 'remote_name').value = 'my-provider';
        named(f.root, 'remote_endpoint').value = 'http://example.test:11434';
        named(f.root, 'remote_token').value = 'synthetic-token';
      } else {
        await providerVersions(f.owner(), entry, model.node, () => {});
        named(f.root, 'provider_pin').value = 'v2';
      }
      await submit(f.root);
      const form = find(f.root, node => node.tag === 'form');
      assert.equal(find(form, node => node.tag === 'fieldset').disabled, uncertain);
      assert.equal(button(form, kind === 'connection' ? 'Connect provider' : 'Save version pin').disabled, uncertain);
      assert.equal(named(f.root, kind === 'connection' ? 'remote_name' : 'provider_pin').value, kind === 'connection' ? 'my-provider' : 'v2');
      if (kind === 'connection') assert.equal(named(f.root, 'remote_token').value, '');
      await submit(f.root);
      assert.equal(writes, uncertain ? 1 : 2);
    });
  }
}
