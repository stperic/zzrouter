import { Lifetime } from './api.mjs';
import { el, text, button, leaveButton, actions, field, input, select, facts, message, problem, markSelection, editorActions, formFeedback, invalidField } from './dom.mjs';
import { details } from './details.mjs';
import { bytes, discoveryKey, discoveryName, discoveryIdentity, searchPath, nextSearchPage, searchSelection, discoveryRows, modelKey } from './model-data.mjs';
import { inspectDeployment } from './deployments.mjs';
import { providerName } from './provider-icons.mjs';
import { modelCount, modelList, modelRow, modelToolbar } from './model-list.mjs';
import { descriptionPreview, modelLink, modelMarkdown } from './discovery-markdown.mjs';
import { discoveryDates, providerCardInfo } from './model-catalog-details.mjs';

const discoveryReadTimeoutMs = 60000;
const hubRepositoryID = /^[\w.-]+\/[\w.-]+$/;
const sortLabels = { downloads: 'Most downloaded', popular: 'Most popular', newest: 'Recently updated',
  modified: 'Recently updated', lastModified: 'Recently updated', name: 'Name A to Z', likes: 'Most liked',
  trendingScore: 'Trending', date: 'Newest first', createdAt: 'Newest first', author: 'Author', context: 'Largest context',
  price: 'Lowest price', 'price-desc': 'Highest price' };

const downloadCountFormat = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 });
const weightFormats = {
  gguf: { label: 'GGUF', hint: 'Choose a model, then select a compatible GGUF file and target node.' },
  safetensors: { label: 'Safetensors', hint: 'Catalog search lists complete, unquantized Safetensors checkpoints.' },
  mlx: { label: 'MLX checkpoint', hint: 'Each checkpoint identifies its required MLX text or vision runtime.' },
};
const discoveryTagGroups = {
  capability: [
    ['Tools', 'blue', 'tools', 'tool-use', 'function-calling'],
    ['Thinking', 'purple', 'thinking', 'reasoning'],
    ['Vision', 'green', 'vision', 'image', 'image-to-text', 'image-text-to-text', 'visual-question-answering'],
    ['Image generation', 'green', 'text-to-image', 'image-generation'],
    ['Image editing', 'green', 'image-to-image', 'image-editing', 'image-inpainting'],
    ['Video generation', 'purple', 'text-to-video', 'image-to-video', 'image-text-to-video', 'video-to-video', 'audio-to-video',
      'text-to-audio-video', 'image-to-audio-video', 'image-text-to-audio-video', 'video-generation'],
    ['Video understanding', 'purple', 'video-text-to-text', 'video-to-text', 'video-classification'],
    ['Embeddings', 'teal', 'embedding', 'embeddings', 'feature-extraction', 'sentence-similarity'],
    ['Reranking', 'teal', 'reranking', 'reranker'],
    ['Decision', 'amber', 'decision', 'classification', 'text-classification', 'zero-shot-classification'],
    ['Speech recognition', 'rose', 'automatic-speech-recognition', 'speech-to-text'],
    ['Text to speech', 'rose', 'text-to-speech'],
    ['Speech to speech', 'rose', 'speech-to-speech'],
    ['Audio generation', 'rose', 'text-to-audio', 'video-to-audio', 'audio-generation', 'text-to-music', 'music-generation'],
    ['Translation', 'blue', 'translation'],
    ['Summarization', 'blue', 'summarization'],
    ['Coding', 'blue', 'code', 'coding', 'code-generation'],
  ],
  general: [
    ['Chat', 'blue', 'chat', 'conversational'],
    ['Text generation', 'blue', 'text-generation', 'text2text-generation'],
    ['Audio', 'rose', 'audio', 'speech', 'audio-to-audio', 'audio-classification'],
  ],
  library: [
    ['Transformers', '', 'transformers'],
    ['Diffusers', '', 'diffusers'],
    ['ComfyUI', '', 'comfyui'],
    ['Sentence Transformers', '', 'sentence-transformers'],
    ['llama.cpp', '', 'llama.cpp', 'llamacpp'],
  ],
  format: [
    ['Safetensors', '', 'safetensors', 'safe-tensors'],
    ['GGUF', '', 'gguf'],
    ['MLX', '', 'mlx', 'mlx-lm', 'mlx-vlm'],
    ['ONNX', '', 'onnx'],
  ],
};
const discoveryTagIndex = new Map(Object.entries(discoveryTagGroups).flatMap(([kind, entries]) =>
  entries.flatMap(([label, tone, ...aliases]) => {
    const tag = { kind, label, tone };
    return aliases.map(alias => [alias, tag]);
  })));

function uniqueDiscoveryTags(tags) {
  const labels = new Map();
  for (const tag of tags) {
    if (typeof tag !== 'string') continue;
    const label = tag.trim();
    const key = label.toLowerCase();
    if (key && !labels.has(key)) labels.set(key, label);
  }
  return [...labels.values()];
}

function discoveryPills(tags) {
  if (!tags.length) return null;
  return el('span', { class: 'model-tags' },
    tags.map(({ label, tone }) => el('span', { class: 'badge', 'data-tone': tone || undefined }, label)));
}

function primaryDiscoveryTags(tags, task, library, verifiedFormat) {
  const present = [...new Set(uniqueDiscoveryTags([task, library, ...tags])
    .map(label => discoveryTagIndex.get(label.toLowerCase())).filter(Boolean))];
  const capabilities = present.filter(tag => tag.kind === 'capability');
  const formats = verifiedFormat ? [discoveryTagIndex.get(verifiedFormat)].filter(Boolean) : present.filter(tag => tag.kind === 'format').slice(0, 2);
  return discoveryPills([
    ...(capabilities.length ? capabilities.slice(0, 3) : present.filter(tag => tag.kind === 'general').slice(0, 1)),
    ...present.filter(tag => tag.kind === 'library').slice(0, 1),
    ...formats,
  ]);
}

function discoveryDate(item) {
  const date = discoveryDates(item)[0];
  return date ? el('span', { class: 'network-meta' }, date[0] + ' ', date[1]) : null;
}

function variantSize(variant) {
  const label = variant?.size_human || variant?.size;
  if (label && label !== '-') return label;
  return variant?.size_bytes > 0 ? bytes(variant.size_bytes) : '';
}

function discoveryStat(icon, label, fullLabel) {
  return el('span', { class: 'discovery-stat', title: fullLabel },
    el('span', { class: `discovery-stat-icon discovery-stat-${icon}`, 'aria-hidden': 'true' }),
    fullLabel ? el('span', { 'aria-hidden': 'true' }, label) : label,
    fullLabel ? el('span', { class: 'visually-hidden' }, fullLabel) : null);
}

function verifiedSelection(compatibility, engine, previous) {
  if (!engine || compatibility?.engine !== engine || !/^[a-f0-9]{40}$/.test(compatibility.revision) ||
      !compatibility.runtime || !compatibility.version || !compatibility.format) return false;
  if (previous && ['engine', 'runtime', 'required_feature', 'version', 'format', 'architecture', 'revision'].some(key => compatibility[key] !== previous[key])) return false;
  return compatibility.format === 'gguf' ? Array.isArray(compatibility.files) && compatibility.files.length > 0 :
    !compatibility.files?.length;
}

async function readDiscoveryPage(api, source, query, position, signal) {
  const result = await api.data(searchPath({ ...query, ...position }), { signal, timeoutMs: discoveryReadTimeoutMs });
  const records = (result.results || []).filter(({ discovery }) => {
    if (source.registry === 'huggingface') {
      return discovery?.provider === source.registry && !discovery.is_cloud && verifiedSelection(discovery.compatibility, source.name);
    }
    return discovery?.provider === source.name && (!source.is_cloud || discovery.is_cloud);
  });
  const next = nextSearchPage(result);
  return { records, result, next: next?.cursor && next.cursor === position.cursor ? undefined : next };
}

function allowsHuggingFaceImport(source) {
  return source?.manual_huggingface === true && source.registry === 'huggingface' && !source.is_cloud;
}

async function filterInstalledRuntimes(api, signal, nodes, selection) {
  const requiredVersion = selection.version;
  const known = version => typeof version === 'string' && version !== '' && version !== 'unknown';
  async function matches(node) {
    const base = selection.engine === selection.runtime;
    const installed = node.providers.find(item => item.key === selection.engine)?.version;
    if (requiredVersion && base && known(installed)) return installed === requiredVersion;
    const query = new URLSearchParams({ node: node.name });
    if (!base) query.set('runtime', selection.runtime);
    const path = '/providers/' + encodeURIComponent(selection.engine) + (base ? '/status?' : '/environment?') + query;
    try {
      const value = await api.data(path, { signal, timeoutMs: 10000 });
      const matchesRuntime = base || value?.provider === selection.engine && value?.runtime === selection.runtime;
      if (!requiredVersion) return value?.installed === true && matchesRuntime && (base || value.node === node.name);
      if (!matchesRuntime) return true;
      const version = base ? value?.version : value?.installed_manifest?.version;
      return value?.installed !== false && (!known(version) || version === requiredVersion);
    } catch { return Boolean(requiredVersion) && !signal.aborted; }
  }
  const targets = [];
  for (let i = 0; i < nodes.length && !signal.aborted; i += 4) {
    const batch = nodes.slice(i, i + 4);
    const allowed = await Promise.all(batch.map(matches));
    targets.push(...batch.filter((_node, index) => allowed[index]));
  }
  return targets;
}

export async function discoverModels(p, selected) {
  const query = input('discovery_query', '', { type: 'search', placeholder: 'Search model names' });
  const provider = select('discovery_provider', [], '');
  const sort = select('discovery_sort', [['', 'Provider default']], '');
  const tags = input('discovery_tags', '', { placeholder: 'Comma-separated tags' });
  const logic = select('discovery_tag_logic', [['AND', 'Match all tags'], ['OR', 'Match any tag']], 'AND');
  const author = input('discovery_author');
  const sourceInfo = el('p', { class: 'muted' });
  const filters = el('details', {}, el('summary', {}, 'More filters'), field('Tags', tags), field('Tag matching', logic), field('Author', author));
  const submitSearch = el('button', { type: 'submit', class: 'primary' }, 'Search');
  const addKnown = leaveButton('Add by model ID', () => {
    const source = sources.find(item => item.name === provider.value);
    const directImport = allowsHuggingFaceImport(source);
    if (!(directImport || source?.is_cloud && source.connection_ready) || !(p.canLeave?.() ?? p.api.canLeave())) return;
    if (selected) p.selectSection?.(undefined, 'discover');
    void choose(undefined);
    const back = () => choose(undefined);
    drawer = details({ ...p, root: workspace }, directImport ? 'Import from Hugging Face' : 'Add cloud model', () => {
      if (drawer?.panel.confirmLeave()) void choose(undefined);
    });
    if (directImport) importFromHuggingFace(drawer, source, back);
    else void deploymentForm(drawer, { provider: source.name, is_cloud: true }, back, source);
  }, p.api);
  addKnown.hidden = true;
  const form = el('form', { class: 'discovery-filters' },
    modelToolbar(field('Inference provider', provider), field('Search', query), field('Sort', sort), submitSearch),
    sourceInfo, el('div', { class: 'filter-actions' }, filters, addKnown));
  const { workspace, feedback, results, pagination } = modelList(form);
  const reads = new Lifetime(); p.scope.signal.addEventListener('abort', () => reads.end(), { once: true });
  let sources = [], drawer, activeProvider = '', activeQuery, activeSort = '', activePage, pages = [{}];
  let restoring;
  const snapshot = () => restoring?.scope.current() ? restoring.saved : ({ provider: provider.value, query: query.value, sort: activePage ? activeSort : sort.value, tags: tags.value,
    logic: logic.value, author: author.value, expanded: filters.open, activeQuery, pages });
  const choose = async (key, _mode, saved) => {
    drawer?.dispose(!key); drawer = undefined; selected = key; markSelection(results, selected);
    const identity = discoveryIdentity(key);
    const listing = restoreSearch(saved, key ? identity.provider : saved?.provider ?? provider.value);
    if (!key) return listing;
    const source = sources.find(item => item.name === identity.provider);
    if (!source) {
      if (['huggingface', 'hf'].includes(identity.provider)) query.value = identity.api_id;
      feedback.replaceChildren(message('Choose an inference provider to search for this model.'));
      return;
    }
    if (source.discovery_available === false) return listing;
    drawer = details({ ...p, root: workspace }, 'Discover model', () => p.go('models', undefined, 'discover'));
    await Promise.all([listing, discoveryDetails(drawer, identity, activePage?.records.find(item => discoveryKey(item.discovery) === key), source)]);
  };
  const updateFilters = () => {
    activeProvider = provider.value;
    const source = sources.find(item => item.name === provider.value);
    const ollama = source?.name === 'ollama';
    const sortOptions = ollama ? ['downloads', 'modified', 'name'] : new Set([...(source?.sort_options || []), ...(source?.client_sorts || [])]);
    sort.replaceChildren(el('option', { value: '' }, 'Provider default'), ...[...sortOptions].map(value => {
      const label = source.is_cloud && value === 'newest' ? 'Newest first' : sortLabels[value] || value;
      const suffix = searchSelection(source, { sort: value }).viewSort ? ' (this page)' : '';
      return el('option', { value }, label + suffix);
    }));
    const huggingFace = source?.registry === 'huggingface';
    tags.disabled = logic.disabled = author.disabled = !huggingFace;
    filters.hidden = tags.disabled;
    query.placeholder = huggingFace ? 'Search Hugging Face' : 'Search model names';
    query.disabled = sort.disabled = submitSearch.disabled = !source || source.discovery_available === false;
    const directImport = allowsHuggingFaceImport(source);
    addKnown.textContent = directImport ? 'Import from Hugging Face' : 'Add by model ID';
    addKnown.hidden = !(directImport || source?.is_cloud && source.connection_ready);
    let hint = weightFormats[source?.weight_format]?.hint;
    if (ollama) hint = 'Choose a local version tag, then select a node running Ollama.';
    if (!hint && !source?.is_cloud && source?.client_filter) hint = 'Search filters the current provider page.';
    sourceInfo.textContent = [huggingFace && 'Hugging Face', source?.browse_query && `Browse starts with ${source.browse_query}.`, hint].filter(Boolean).join(' · ');
    sourceInfo.hidden = !sourceInfo.textContent || source?.discovery_available === false;
  };
  function restoreSearch(saved, name, refresh = false) {
    const next = sources.some(item => item.name === name) ? name : '';
    if (saved?.provider !== next) saved = undefined;
    const changed = refresh || provider.value !== next || (saved && (activeQuery !== saved.activeQuery || pages !== saved.pages));
    if (changed) { provider.value = next; updateFilters(); }
    if (saved) {
      query.value = saved.query; tags.value = saved.tags; author.value = saved.author;
      logic.value = saved.logic; filters.open = saved.expanded;
      if ([...sort.children].some(option => option.value === saved.sort)) sort.value = saved.sort;
    }
    if (changed) return read(saved?.pages, saved?.activeQuery, sort.value, saved);
    if (saved && activePage && results.getAttribute('aria-busy') === 'true') {
      reads.end();
      results.removeAttribute('aria-busy');
      renderPage(sources.find(item => item.name === next));
    }
  }
  const configureProvider = source => leaveButton('Configure provider', () => p.go('providers', `cloud/${source.name}`), p.api);
  const refreshProviders = () => leaveButton('Refresh providers', loadSources, p.api);
  const formQuery = (source, requestedSort = sort.value) => searchSelection(source,
    { query: query.value.trim(), sort: requestedSort, tags: tags.disabled ? '' : tags.value.trim(),
      logic: logic.value, author: author.disabled ? '' : author.value.trim() });
  async function read(pageHistory = [{}], selection, requestedSort = sort.value, saved) {
    if (!sources.length || !p.current() || !(p.canLeave?.() ?? p.api.canLeave())) return;
    const source = sources.find(item => item.name === provider.value);
    const sameCatalog = source?.registry === 'huggingface' && source.discovery_available !== false && activeQuery?.provider === source.name;
    if (!sameCatalog) {
      activeQuery = activePage = undefined; pages = [{}]; results.replaceChildren(); results.removeAttribute('aria-busy');
    }
    pagination.replaceChildren();
    if (!source) {
      reads.end();
      feedback.replaceChildren(message('Choose an inference provider to search its models.'));
      return;
    }
    selection ??= formQuery(source, requestedSort);
    const scope = reads.next(), signal = AbortSignal.any([p.scope.signal, scope.signal]);
    if (source.discovery_available === false) {
      const unsupported = source.discovery_supported === false;
      if (source.registry === 'huggingface') {
        feedback.replaceChildren(message(unsupported ? 'The coordinator has no compatibility information for this provider release.' :
          'The coordinator needs a Hugging Face registry connection to search this provider.', 'warning'), refreshProviders());
        return;
      }
      let instruction = 'Add the provider’s credentials, such as an API key, to browse its models.';
      if (unsupported) {
        instruction = 'Model discovery is unavailable through this connection.';
        if (source.connection_ready === false) instruction = 'Configure this connection to add a model by ID.';
        if (source.connection_ready) instruction = source.name === 'azure' ? 'Enter the Azure deployment name to register it with this connection.' :
          'This connection has no model catalog. Enter a known model ID to register it.';
      }
      feedback.replaceChildren(message(instruction, source.connection_ready ? '' : 'warning'),
        actions((source.connection_ready === false || !unsupported) && configureProvider(source), refreshProviders()));
      return;
    }
    let loading = source.registry === 'huggingface' ? 'Searching Hugging Face…' : 'Searching models…';
    if (sameCatalog && requestedSort !== activeSort) loading = `Loading ${sortLabels[requestedSort]?.toLowerCase() || 'provider default'} results…`;
    else if (sameCatalog && selection === activeQuery) loading = 'Loading page…';
    feedback.replaceChildren(message(loading));
    results.setAttribute('aria-busy', 'true');
    // A second history navigation can arrive before the destination page does.
    restoring = saved && { scope, saved };
    try {
      const page = await readDiscoveryPage(p.api, source, selection, pageHistory.at(-1), signal);
      if (!p.current() || !scope.current()) return;
      activeQuery = selection; activeSort = requestedSort; activePage = page; sort.value = requestedSort;
      pages = pageHistory;
      renderPage(source);
    } catch (error) {
      if (!p.current() || !scope.current()) return;
      const retry = leaveButton('Retry search', () => read(pageHistory, selection, requestedSort), p.api);
      if (sameCatalog) {
        sort.value = activeSort;
        renderPagination();
      }
      if (source.is_cloud && error.code === 'provider_connection_unavailable') {
        feedback.replaceChildren(problem(error), actions(configureProvider(source), refreshProviders()));
      } else {
        feedback.replaceChildren(problem(error), retry);
      }
    } finally {
      if (restoring?.scope === scope) restoring = undefined;
      if (p.current() && scope.current()) results.removeAttribute('aria-busy');
    }
  }
  function renderPage(source) {
    const visible = discoveryRows(activePage.records, activeQuery);
    const nameCounts = new Map();
    for (const { discovery } of visible) {
      const name = discoveryName(discovery);
      nameCounts.set(name, (nameCounts.get(name) || 0) + 1);
    }
    results.replaceChildren(...visible.map(({ discovery: item, pipeline_tag: task, library_name: library }) => {
      const key = discoveryKey(item);
      const name = discoveryName(item);
      const ollama = item.provider === 'ollama';
      const tags = uniqueDiscoveryTags(item.tags || []);
      const tagCount = ollama ? item.variant_count : tags.length;
      const metadata = [
        item.compatibility ? el('span', {}, `${item.compatibility.runtime} ${item.compatibility.version}`) : null,
        item.downloads > 0 ? discoveryStat('download', downloadCountFormat.format(item.downloads),
          `${item.downloads.toLocaleString()} ${item.downloads === 1 ? 'download' : 'downloads'}`) : null,
        item.likes > 0 ? el('span', {}, `${downloadCountFormat.format(item.likes)} ${item.likes === 1 ? 'like' : 'likes'}`) : null,
        item.trending_score > 0 ? el('span', {}, `Trend ${downloadCountFormat.format(item.trending_score)}`) : null,
        tagCount > 0 ? discoveryStat('tag', `${tagCount.toLocaleString()} ${tagCount === 1 ? 'tag' : 'tags'}`) : null,
        !ollama && item.size_bytes > 0 ? el('span', {}, bytes(item.size_bytes)) : null,
        item.context_length ? el('span', {}, `${item.context_length.toLocaleString()} token context`) : null,
        ...(item.parameter_sizes || []).map(size => el('span', { class: 'badge discovery-parameter' }, size)),
      ].filter(Boolean);
      return modelRow(p.api, { key, name, open: () => p.go('models', key, 'discover'), date: discoveryDate(item),
        tags: primaryDiscoveryTags(tags, task, library, item.compatibility?.format),
        source: nameCounts.get(name) > 1 && item.api_id !== name ? item.api_id : '',
        description: item.description !== name && item.description !== item.api_id ? descriptionPreview(item.description) : '', stats: metadata });
    }));
    markSelection(results, selected);
    const { result, next } = activePage;
    const pageCount = source.registry === 'huggingface';
    const count = modelCount(visible.length) + (pageCount ? ' on this page' : '');
    const total = !pageCount && result.total > visible.length ? ` · ${result.is_total_exact ? '' : 'about '}${result.total.toLocaleString()} total` : '';
    feedback.replaceChildren(text(visible.length ? count + total : next ? 'No matches on this page. Try the next page.' : 'No models match this search.', 'muted'));
    if (result.warning?.detail) feedback.append(message(result.warning.detail, 'warning'));
    renderPagination();
  }
  function renderPagination() {
    const next = activePage?.next;
    pagination.replaceChildren();
    if (pages.length > 1) pagination.append(leaveButton('Previous', () => read(pages.slice(0, -1), activeQuery, activeSort), p.api));
    if (next) pagination.append(leaveButton('Next', () => read([...pages, next], activeQuery, activeSort), p.api));
  }
  provider.addEventListener('change', () => {
    if (drawer && !(p.canLeave?.() ?? drawer.panel.confirmLeave())) {
      provider.value = activeProvider;
      return;
    }
    if (drawer || selected) { void choose(undefined); p.selectSection?.(undefined, 'discover'); }
    updateFilters();
    void read();
  });
  sort.addEventListener('change', () => {
    if (!(p.canLeave?.() ?? p.api.canLeave())) { sort.value = activeSort; return; }
    const source = sources.find(item => item.name === provider.value);
    if (source?.registry !== 'huggingface' || activeQuery?.provider !== source.name || !activePage) { void read(); return; }
    const selection = formQuery(source);
    const filtersChanged = ['query', 'namePattern', 'tags', 'logic', 'author'].some(key => selection[key] !== activeQuery[key]);
    if (!filtersChanged && (selection.viewSort || selection.sort === activeQuery.sort)) {
      reads.end();
      results.removeAttribute('aria-busy');
      activeSort = sort.value;
      activeQuery = { ...activeQuery, viewSort: selection.viewSort };
      renderPage(source);
      return;
    }
    void read(undefined, selection);
  });
  form.addEventListener('submit', event => { event.preventDefault(); void read(); });
  async function loadSources() {
    const firstCatalog = !sources.length;
    const saved = firstCatalog ? p.historyView : snapshot();
    const preferred = selected ? discoveryIdentity(selected).provider : saved?.provider ?? p.computeProvider;
    const scope = reads.next();
    const signal = AbortSignal.any([p.scope.signal, scope.signal]);
    feedback.replaceChildren(message('Checking provider availability…'));
    try {
      const catalog = await p.api.data('/search?type=providers', { signal });
      if (!p.current() || !scope.current()) return;
      sources = (catalog.results || []).filter(item => !['all', 'hf', 'huggingface'].includes(item.name));
      const available = el('optgroup', { label: 'Available' });
      const manual = el('optgroup', { label: 'Enter a model ID' });
      const setup = el('optgroup', { label: 'Setup required' });
      const unsupported = el('optgroup', { label: 'Catalog unavailable' });
      for (const item of sources) {
        let group = item.discovery_available === false ? setup : available;
        if (item.discovery_supported === false) group = allowsHuggingFaceImport(item) || item.is_cloud && item.connection_ready ? manual : unsupported;
        if (item.connection_ready === false) group = setup;
        const format = weightFormats[item.weight_format]?.label;
        const method = format || (item.name === 'ollama' ? 'local tags' : item.is_cloud ? (item.discovery_supported === false ? 'by ID' : 'cloud catalog') : '');
        group.append(el('option', { value: item.name }, [item.display_name || item.name, method].filter(Boolean).join(' · ')));
      }
      provider.replaceChildren(el('option', { value: '' }, 'Choose a provider…'), ...[available, manual, setup, unsupported].filter(group => group.childElementCount));
      provider.disabled = !sources.length;
      p.handleSelection?.(choose, (_key, mode) => mode === 'discover', snapshot);
      const listing = restoreSearch(saved, preferred, true);
      if (!sources.length) feedback.replaceChildren(message('The coordinator did not declare any model discovery providers.'), refreshProviders());
      await Promise.all([listing, firstCatalog && selected && sources.length ? choose(selected) : undefined]);
    } catch (error) {
      if (p.current() && scope.current()) feedback.replaceChildren(problem(error), refreshProviders());
    }
  }
  provider.disabled = true;
  updateFilters();
  p.root.append(workspace);
  await loadSources();
}

export async function discoveryDetails(p, identity, initial, source) {
  const cardPath = `/models/card/${encodeURIComponent(identity.provider)}/${identity.api_id.split('/').map(encodeURIComponent).join('/')}`;
  const show = async () => {
    const owner = p.panel.view('Discover model');
    owner.root.append(message('Loading model card…'));
    try {
      const revision = identity.revision || initial?.discovery?.compatibility?.revision;
      const value = await p.api.data(cardPath + (revision ? '?' + new URLSearchParams({ revision }) : ''), { signal: owner.scope.signal, timeoutMs: discoveryReadTimeoutMs });
      if (!owner.current()) return;
      if (!value.discovery && !initial?.discovery) throw new Error('The coordinator returned no discovery metadata for this model.');
      const model = { ...initial?.discovery, ...value.discovery };
      const scoped = source?.registry === 'huggingface' || initial?.discovery?.compatibility || model.provider !== identity.provider || model.provider === 'huggingface';
      if (scoped && (!sameHubRepository(value.discovery?.api_id, identity.api_id) || value.discovery.provider !== 'huggingface' || value.discovery.is_cloud ||
          (revision && value.discovery.compatibility?.revision !== revision) ||
          !verifiedSelection(value.discovery.compatibility, identity.provider, initial?.discovery?.compatibility))) {
        throw new Error('The coordinator could not verify this model for the selected provider. Search again to refresh its compatibility.');
      }
      if (!scoped && (model.provider !== identity.provider || model.api_id !== identity.api_id || (source?.is_cloud && !model.is_cloud))) {
        throw new Error('The returned model does not match the selected provider and model ID.');
      }
      const native = Object.fromEntries([...Object.entries(initial || {}), ...Object.entries(value)]
        .filter(([, item]) => item !== null && item !== undefined && item !== ''));
      const tags = uniqueDiscoveryTags([...(model.tags || []), ...(initial?.discovery?.tags || [])]);
      const info = providerCardInfo(model, native);
      const description = discoveryDescription(owner, cardPath, model, info.base);
      const allTags = tags.length ? el('details', { class: 'discovery-all-tags' }, el('summary', {}, 'All tags'),
        discoveryPills(tags.map(label => ({ label, tone: discoveryTagIndex.get(label.toLowerCase())?.tone })))) : null;
      owner.root.replaceChildren(...[
        el('h2', {}, discoveryName(model)), providerName(identity.provider, identity.provider),
        model.compatibility && facts([['Registry', model.provider], ['Runtime', [model.compatibility.runtime, model.compatibility.version].filter(Boolean).join(' ')], ['Weights', model.compatibility.format]]), description,
        primaryDiscoveryTags(tags, native.pipeline_tag, native.library_name, model.compatibility?.format), info.facts,
        actions(leaveButton(model.is_cloud ? 'Add cloud model' : 'Download', () => deploymentForm(owner.panel.view(model.is_cloud ? 'Add cloud model' : 'Download model'), model, show, source), p.api, 'primary')),
        info.links, allTags, ...info.extras,
      ].filter(Boolean));
    } catch (error) { if (owner.current()) owner.root.replaceChildren(problem(error), leaveButton('Reload model card', show, p.api)); }
  };
  await show();
}

function discoveryDescription(p, path, model, base) {
  const excerpt = model.description;
  if (typeof excerpt !== 'string' || !excerpt.trim() || excerpt === model.api_id || excerpt === model.display_name) return null;
  const preview = modelMarkdown(excerpt, base);
  if (model.provider !== 'openrouter' || !base || !/(?:\.{3}|…)\s*$/.test(excerpt)) return preview;

  const body = el('div', { id: 'discover-model-description' }, preview);
  const status = el('span', { role: 'status', class: 'muted' });
  const toggle = button('Read full description', read);
  toggle.setAttribute('aria-controls', body.id);
  toggle.setAttribute('aria-expanded', 'false');
  let full, loading = false;
  function display(expanded) {
    body.replaceChildren(expanded ? full : preview);
    toggle.textContent = expanded ? 'Show less' : 'Read full description';
    toggle.setAttribute('aria-expanded', String(expanded));
  }
  async function read() {
    if (loading) return;
    if (full) {
      display(toggle.getAttribute('aria-expanded') === 'false');
      return;
    }
    loading = true;
    toggle.setAttribute('aria-disabled', 'true');
    status.textContent = 'Loading full description…';
    try {
      const data = await p.api.data(path + '?full_description=true', { signal: p.scope.signal, timeoutMs: discoveryReadTimeoutMs });
      const description = data.discovery?.description;
      if (p.current() && typeof description === 'string' && description.length > excerpt.length) {
        full = modelMarkdown(description, base);
        display(true);
        return;
      }
    } catch {
      // The excerpt and public page are still available if the request fails.
    } finally {
      loading = false;
      status.textContent = '';
      toggle.removeAttribute('aria-disabled');
    }
    if (p.current()) {
      const link = modelLink('Read on OpenRouter', base);
      const focused = document.activeElement === toggle;
      toggle.replaceWith(link);
      if (focused) link.focus();
    }
  }
  return el('div', {}, body, el('div', { class: 'actions discovery-links' }, toggle, status));
}

function sameHubRepository(a, b) {
  return typeof a === 'string' && typeof b === 'string' && (a === b ||
    hubRepositoryID.test(a) && hubRepositoryID.test(b) && a.toLowerCase() === b.toLowerCase());
}

function importTarget(preview, reference, source) {
  const selection = preview?.manual_selection, id = preview?.model_id;
  if (preview?.compatibility || !id || !selection?.runtime || selection.version || selection.engine !== source.name ||
      !/^[a-f0-9]{40}$/.test(selection.revision) || !Object.hasOwn(weightFormats, selection.format) ||
      (source.weight_format && selection.format !== source.weight_format)) return;
  if (selection.format === 'gguf' ? !Array.isArray(selection.files) || !selection.files.length :
    !selection.architecture || selection.files?.length) return;
  if (typeof id !== 'string' || !hubRepositoryID.test(id)) return;
  const model = { provider: 'huggingface', api_id: id };
  if (sameHubRepository(reference, id)) return model;
  // Keep the original path until matching the exact entrypoint, including its escapes.
  const url = reference.match(/^https:\/\/huggingface\.co(\/[^?#]*)/i);
  if (!url) return;
  const path = url[1].replace(/\/$/, '');
  const parts = path.match(/^\/([^/]+\/[^/]+)(?:\/(.+))?$/);
  if (!parts || !sameHubRepository(parts[1], id)) return;
  if (!parts[2] || parts[2] === 'tree/main') return model;
  const link = parts[2].match(/^(?:blob|resolve)\/main\/(.+)$/);
  if (!link || selection.format !== 'gguf' || /%2f/i.test(link[1])) return;
  try {
    const file = decodeURIComponent(link[1]);
    if (!/\.gguf$/i.test(file) || /[\\:\p{Cc}]/u.test(file) || file.split('/').some(part => !part || part === '.' || part === '..') ||
        selection.files.length !== 1 || selection.files[0] !== file ||
        !Array.isArray(preview.variants) || preview.variants.length !== 1 || preview.variants[0]?.file !== file) return;
    return { ...model, linkedFile: file };
  } catch { return; }
}

function importFromHuggingFace(p, source, back, previous = '') {
  const form = el('form', { class: 'entity-editor' });
  const reference = input('huggingface_model', previous, { required: true, spellcheck: 'false', placeholder: 'https://huggingface.co/publisher/model' });
  const inspect = el('button', { type: 'submit', class: 'primary' }, 'Inspect repository');
  const feedback = el('div', { 'aria-live': 'polite' });
  const validation = formFeedback(form, feedback);
  const reads = new Lifetime();
  p.scope.signal.addEventListener('abort', () => reads.end(), { once: true });
  form.append(el('h2', {}, 'Advanced import'),
    text(`Use a model outside the ${source.display_name || source.name} catalog. Runtime compatibility is unverified.`),
    field('Hugging Face model URL or ID', reference, source.weight_format === 'gguf' ?
      'Use publisher/model, a model page, or a link to a specific GGUF file on main.' : 'Model IDs use the form publisher/model.'),
    feedback, actions(inspect, leaveButton('Cancel', back, p.api)));
  p.root.append(form);
  reference.focus();
  reference.addEventListener('input', () => { reads.end(); inspect.disabled = false; feedback.replaceChildren(); });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (!p.current() || inspect.disabled || !form.reportValidity()) return;
    const id = reference.value.trim();
    if (!id) { validation.error(invalidField('Enter a Hugging Face model URL or ID.', reference)); return; }
    const scope = reads.next(), signal = AbortSignal.any([p.scope.signal, scope.signal]);
    inspect.disabled = true;
    feedback.replaceChildren(message('Inspecting repository weights…'));
    try {
      const query = new URLSearchParams({ id, engine: source.name, manual: 'true' });
      const preview = await p.api.data('/registries/huggingface/variants?' + query, { signal, timeoutMs: discoveryReadTimeoutMs });
      if (!p.current() || !scope.current()) return;
      const model = importTarget(preview, id, source);
      if (!model) throw new Error('The coordinator did not return importable weights for this repository and provider.');
      const editReference = () => importFromHuggingFace(p.panel.view('Import from Hugging Face'), source, back, id);
      await deploymentForm(p.panel.view('Download model'), model, editReference, source, preview);
    } catch (error) {
      if (!p.current() || !scope.current()) return;
      inspect.disabled = false;
      validation.error(error);
    }
  });
}

export async function deploymentForm(p, model, back, source, manualPreview) {
  const ollama = model.provider === 'ollama';
  const [modelID, requestedTag] = ollama ? model.api_id.split(':', 2) : [model.api_id];
  const selection = manualPreview?.manual_selection || model.compatibility;
  const requiredFeature = selection?.required_feature;
  if (!model.is_cloud && !ollama && !manualPreview && !verifiedSelection(selection, selection?.engine)) {
    p.root.append(message('Choose an inference provider in Discover to verify this download.', 'warning'));
    return;
  }
  const provider = selection?.engine || model.provider;
  const form = el('form', { class: 'entity-editor' }), draft = p.trackDraft?.(form);
  const manualID = model.is_cloud && !model.api_id ? input('cloud_model_id', '', { required: true, spellcheck: 'false' }) : null;
  const idLabel = provider === 'azure' ? 'Deployment name' : 'Model ID';
  const controls = el('fieldset', { 'data-protected-actions': true });
  const file = select('download_file', [['', ollama ? 'Loading versions…' : 'Registry default']], '');
  const versionInfo = el('p', { class: 'muted', 'aria-live': 'polite', hidden: true });
  const featureChoices = el('div'), nodeChoices = el('div'), assessment = el('div'), review = el('div');
  const feedback = el('div', { 'aria-live': 'polite' });
  const validation = formFeedback(form, feedback, key => ({ file, nodes: nodeChoices, features: featureChoices })[key]);
  const force = input('download_force', '', { type: 'checkbox' }), restart = input('download_restart', '', { type: 'checkbox' });
  const check = button('Review download', reviewDownload, 'primary');
  const submit = el('button', { type: 'submit', class: 'primary', hidden: !model.is_cloud, 'data-protected-actions': true }, model.is_cloud ? 'Add cloud model' : 'Start download');
  const chooseFile = ollama || selection?.format === 'gguf';
  const edit = button('Edit selection', () => { invalidate(); (chooseFile ? file : selections.values().next().value || check).focus(); });
  edit.hidden = true;
  const reads = new Lifetime(); p.scope.signal.addEventListener('abort', () => reads.end(), { once: true });
  let variants = [], features = [], selections = new Map(), featureInputs = new Map(), reviewed, busy = false, blocked = false;
  let downloadReady = false;
  file.disabled = check.disabled = !model.is_cloud;
  controls.append(el('h2', {}, manualID ? 'Register with ' + provider : discoveryName(model)));
  if (model.display_name && model.display_name !== model.api_id) controls.append(text(model.api_id, 'muted'));
  const selectionFacts = [];
  if (selection) selectionFacts.push(['Required runtime', [selection.runtime, model.compatibility?.version].filter(Boolean).join(' ')]);
  if (requiredFeature) selectionFacts.push(['Feature enabled for this download', requiredFeature]);
  if (manualPreview) selectionFacts.push(['Compatibility', 'Unverified'], ['Hugging Face revision', selection.revision]);
  if (manualPreview && !chooseFile) {
    selectionFacts.push(['Architecture', selection.architecture]);
    if (manualPreview.total_size_bytes > 0) selectionFacts.push(['Repository size', bytes(manualPreview.total_size_bytes)]);
  }
  if (!model.is_cloud) controls.append(facts([['Inference provider', provider], ...selectionFacts,
    ...(!chooseFile ? [['Weights', `Complete ${selection.format} checkpoint`]] : [])]),
    ...(chooseFile ? [field(ollama ? 'Version tag' : 'Weights variant', file)] : []), ...(ollama ? [versionInfo] : []), featureChoices,
    el('section', { class: 'access-section' }, el('h3', {}, 'Target nodes'), ...(model.compatibility ? [text('The coordinator checks the installed runtime version before download.', 'muted')] : []), nodeChoices, assessment),
    el('details', {}, el('summary', {}, 'Advanced options'), field('Replace existing files', force), field('Restart affected running models after download', restart)));
  else if (manualID) controls.append(field(idLabel, manualID, provider === 'azure' ? 'Use the name assigned to the deployment in your Azure resource.' :
    'Use the exact identifier your provider accepts for inference.'));
  else controls.append(text(`Register this model with ${model.provider}. No local download is required.`, 'muted'));
  const routingOff = model.is_cloud && source?.enabled === false && source.connection_ready === true;
  if (routingOff) controls.append(text('Routing is disabled. Enable this provider to use its registered models.', 'muted'));
  const footer = editorActions(model.is_cloud ? submit : check, back, p.api, draft);
  if (!model.is_cloud) footer.prepend(submit, edit);
  form.append(feedback, controls, review, footer);
  p.root.append(form);
  function invalidate() {
    reviewed = undefined;
    controls.hidden = check.hidden = false;
    submit.hidden = !model.is_cloud;
    edit.hidden = true;
    review.replaceChildren();
  }
  form.addEventListener('input', invalidate); form.addEventListener('change', invalidate);
  const selectedVariant = () => variants.find(item => (item.file || item.name) === file.value);
  const selectedFormat = () => {
    if (selection) return selection.format;
    if (selectedVariant()?.is_mlx) return 'mlx';
    return /\.gguf$/i.test(file.value) ? 'gguf' : '';
  };
  function body() {
    const selectedFeatures = [...featureInputs].filter(([, control]) => control.checked).map(([name]) => name);
    if (requiredFeature) selectedFeatures.push(requiredFeature);
    return { model: manualID ? manualID.value.trim() : modelID, registry: model.provider, provider, ...(!model.is_cloud ? { nodes: [...selections].filter(([, control]) => control.checked).map(([name]) => name), ...(file.value ? { file: file.value } : {}),
      ...(selection ? { discovery_revision: selection.revision } : {}), ...(manualPreview ? { manual: true } : {}),
      ...(selectedFormat() ? { format: selectedFormat() } : {}),
      ...(features.length ? { features: selectedFeatures } : {}), ...(force.checked ? { force: true } : {}), ...(restart.checked ? { restart: 'affected' } : {}) } : {}) };
  }
  function showNodes(targets, memory) {
    const previous = selections;
    selections = new Map();
    nodeChoices.replaceChildren(...targets.map(node => {
      const control = input('node_' + node.name, '', { type: 'checkbox', checked: previous.get(node.name)?.checked ?? Boolean(p.computeNode) });
      selections.set(node.name, control);
      const status = memory.get(node.name)?.status === 'unknown' ? 'Memory fit has not been measured.' : '';
      return field(node.name, control, status);
    }));
  }
  async function loadTargets() {
    const variant = selectedVariant();
    const scope = reads.next(), signal = AbortSignal.any([p.scope.signal, scope.signal]);
    downloadReady = false;
    check.disabled = true;
    versionInfo.textContent = [variant?.is_mlx ? 'MLX' : '', variant?.input, variant?.context && variant.context !== '-' ? `${variant.context} context` : ''].filter(Boolean).join(' · ');
    versionInfo.hidden = !versionInfo.textContent;
    nodeChoices.replaceChildren();
    if (file.required && !variant) {
      assessment.replaceChildren(text(ollama ? 'Choose a version to see eligible nodes.' : 'Choose a variant to see eligible nodes.', 'muted'));
      return;
    }
    assessment.replaceChildren(message(ollama ? 'Checking nodes for this version…' : 'Checking nodes for this download…'));
    const query = new URLSearchParams({ model: ollama ? `${modelID}:${variant.name}` : modelID, registry: model.provider, provider });
    const format = selectedFormat();
    if (format) query.set('format', format);
    const architecture = format === 'gguf' ? variant?.architecture : selection?.architecture;
    if (architecture) query.set('architecture', architecture);
    if (selection && ['safetensors', 'mlx'].includes(format)) query.set('pinned_files', 'true');
    try {
      const [inventory, capacity] = await Promise.all([
        p.api.list('/nodes', { signal }),
        p.api.request('/zzrouter/v1/nodes/compatible?' + query, { signal, timeoutMs: discoveryReadTimeoutMs }),
      ]);
      if (!p.current() || !scope.current()) return;
      if (p.computeNode && !inventory.some(node => node.name === p.computeNode)) {
        assessment.replaceChildren(message(`${p.computeNode} is not in the current inventory. Reconnect it before downloading a model.`, 'warning'), leaveButton('Refresh nodes', loadTargets, p.api));
        return;
      }
      const unavailable = ['provider_not_eligible', 'node_unreachable', 'node_outdated', 'assessment_failed'];
      const eligible = new Map((capacity.metadata?.assessments || []).filter(item => item.provider === provider &&
        (item.status === 'fit' || item.status === 'unknown' && !unavailable.includes(item.unknown_cause))).map(item => [item.node, item]));
      const candidates = inventory.filter(node => (!p.computeNode || p.computeNode === node.name) && node.health_status === 'healthy' &&
        eligible.has(node.name) && node.providers?.some(item => item.key === provider &&
          (ollama ? item.running === true : item.state === 'live' && item.run_scope !== 'node')));
      const targets = selection ? await filterInstalledRuntimes(p.api, signal, candidates, selection) : candidates;
      if (!p.current() || !scope.current()) return;
      showNodes(targets, eligible);
      assessment.replaceChildren();
      if (!targets.length) assessment.append(message(ollama ?
        (p.computeNode ? `No running Ollama provider on ${p.computeNode} was confirmed eligible for this version.` :
          'No running Ollama provider on a healthy node was confirmed eligible for this version.') :
        'No healthy node was confirmed eligible for this provider and model.', 'warning'), leaveButton('Retry eligibility', loadTargets, p.api));
      downloadReady = targets.length > 0;
      check.disabled = !downloadReady;
    } catch (error) {
      if (p.current() && scope.current()) assessment.replaceChildren(problem(error), leaveButton('Retry eligibility', loadTargets, p.api));
    }
  }
  async function loadChoices() {
    invalidate();
    const scope = reads.next(), signal = AbortSignal.any([p.scope.signal, scope.signal]);
    const selectedFile = file.value || (manualPreview ? model.linkedFile : requestedTag);
    downloadReady = false;
    file.disabled = true; check.disabled = true; featureInputs = new Map(); features = [];
    feedback.replaceChildren(); featureChoices.replaceChildren(); nodeChoices.replaceChildren();
    assessment.replaceChildren(message(ollama ? 'Reading versions…' : 'Reading model files…'));
    const gguf = selection?.format === 'gguf';
    const path = gguf && !manualPreview ? '/registries/huggingface/variants?' + new URLSearchParams({ id: model.api_id, engine: provider, revision: selection.revision }) :
      ollama ? '/registries/ollama/tags?' + new URLSearchParams({ id: modelID }) : '';
    let value;
    try {
      value = manualPreview || (path ? await p.api.data(path, { signal, timeoutMs: discoveryReadTimeoutMs }) : {});
      if (ollama && value.model_id !== modelID) throw new Error('The version list did not match the selected Ollama model.');
      if (gguf && !manualPreview && (!sameHubRepository(value.model_id, model.api_id) || !verifiedSelection(value.compatibility, provider, selection))) {
        throw new Error('The coordinator could not verify the weights for this provider and revision.');
      }
    }
    catch (error) {
      if (!p.current() || !scope.current()) return;
      file.replaceChildren(el('option', { value: '' }, 'Versions unavailable'));
      assessment.replaceChildren();
      feedback.append(problem(error), leaveButton('Retry download options', loadChoices, p.api));
      return;
    }
    if (!p.current() || !scope.current()) return;
    const available = value.variants || value.tags || [];
    const files = (manualPreview ? selection : value.compatibility)?.files || [];
    variants = ollama ? available.filter(item => !item.is_cloud) : available.filter(item => files.includes(item.file));
    features = (value.features || []).filter(item => item.feature !== requiredFeature);
    const placeholder = ollama ? (variants.length ? 'Choose a version…' : 'No local versions') :
      gguf ? (variants.length ? 'Choose a variant…' : 'No selectable variants') : `Complete ${selection.format} checkpoint`;
    file.replaceChildren(el('option', { value: '' }, placeholder), ...variants.map(item => {
      return el('option', { value: item.file || item.name },
        [item.file || item.name, item.quantization, item.architecture, item.is_mlx ? 'MLX' : '', variantSize(item), item.input,
          item.shards > 1 ? `${item.shards} shards` : ''].filter(Boolean).join(' · '));
    }));
    file.required = ollama || gguf;
    if (variants.some(item => (item.file || item.name) === selectedFile)) file.value = selectedFile;
    else if (requestedTag) feedback.append(message(`Version ${requestedTag} is unavailable for local download.`, 'warning'));
    else if (ollama && !variants.length) feedback.append(message('The registry returned no downloadable versions for this model.', 'warning'));
    if (gguf && !variants.length) feedback.append(message('No selectable GGUF weights were returned for this provider and revision.', 'warning'));
    if (ollama && available.some(item => item.is_cloud)) featureChoices.append(text('Hosted versions are listed under Ollama Cloud in Discover.', 'muted'));
    if (features.length) featureChoices.append(el('h3', {}, 'Optional model features'), text('Feature files are downloaded alongside the selected weights.', 'muted'), ...features.map(item => {
      const control = input('feature_' + item.feature, '', { type: 'checkbox' }); featureInputs.set(item.feature, control);
      return field(`${item.feature} · ${item.size_human || bytes(item.size_bytes)}`, control, item.file);
    }));
    file.disabled = !variants.length;
    assessment.replaceChildren();
    if (!file.required || variants.length) await loadTargets();
  }
  function reviewDownload() {
    if (!downloadReady || busy || blocked || !p.current() || !form.reportValidity()) return;
    const value = body();
    if (!model.is_cloud && !value.nodes.length) { validation.error(invalidField('Select at least one target node.', selections.values().next().value || nodeChoices)); return; }
    reviewed = value;
    const heading = el('h2', { tabindex: '-1' }, 'Review download');
    const variant = selectedVariant();
    const size = variantSize(variant);
    const optionalFeatures = value.features?.filter(name => name !== requiredFeature);
    feedback.replaceChildren();
    controls.hidden = check.hidden = true;
    review.replaceChildren(heading, facts([['Model', value.model], ['Registry', value.registry], ['Provider', value.provider], ...selectionFacts,
      ['Target nodes', value.nodes.join(', ')], [ollama ? 'Version tag' : 'Weights variant', value.file || `Complete ${value.format} checkpoint`],
      ...(variant?.is_mlx ? [['Format', 'MLX']] : []), ...(variant?.input ? [['Input', variant.input]] : []),
      ...(size ? [['Storage per node', size]] : []), ...(optionalFeatures?.length ? [['Optional features', optionalFeatures.join(', ')]] : []),
      ...(value.force ? [['Replace files', 'Yes']] : []), ...(value.restart ? [['Restart affected runs', 'Yes']] : [])]),
      ...(model.compatibility ? [text('The coordinator checks the installed runtime version before download.', 'muted')] : []));
    submit.hidden = edit.hidden = false;
    heading.focus();
  }
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if ((!model.is_cloud && !reviewed) || busy || blocked || !p.current() || !p.api.canChange() || !form.reportValidity()) return;
    if (manualID && !manualID.value.trim()) { validation.error(invalidField(`Enter a ${idLabel.toLowerCase()}.`, manualID)); return; }
    busy = true; blocked = true; controls.disabled = true; submit.disabled = true;
    const submitted = model.is_cloud ? body() : reviewed;
    let result, error;
    try { result = await p.api.data('/deployments', { method: 'POST', body: submitted, signal: p.scope.signal, timeoutMs: 120000, idempotencyKey: crypto.randomUUID() }); }
    catch (reason) { error = reason; }
    if (!p.current()) return;
    draft?.clean();
    const owner = p.panel.view(model.is_cloud ? 'Add cloud model' : 'Download result');
    if (model.is_cloud) {
      const target = result?.nodes?.length === 1 ? result.nodes[0] : undefined;
      const status = result?.nodes_failed ? 'failed' : result?.nodes_skipped ? 'skipped' : target?.status || result?.status;
      const completed = !error && result?.id && result.status === 'completed' && status === 'completed';
      if (completed) {
        owner.root.append(message('Model added. Reading its current details…'));
        try {
          const node = target?.node;
          if (!node) throw new Error('The coordinator did not report the registration owner.');
          const query = new URLSearchParams({ model: submitted.model, provider: submitted.registry, registry: submitted.registry, node });
          const records = await p.api.list('/models?' + query, { signal: owner.scope.signal });
          if (!owner.current()) return;
          const matches = records.filter(item => item.is_cloud && item.name === submitted.model && item.assigned_app === submitted.registry && item.source_repo === submitted.registry && item.node === node);
          if (!matches.length && routingOff) {
            const catalog = await p.api.data('/search?type=providers', { signal: owner.scope.signal });
            if (!owner.current()) return;
            const connection = catalog.results?.find(item => item.name === submitted.provider);
            if (connection?.enabled === false && connection.connection_ready) {
              owner.root.replaceChildren(el('h2', {}, submitted.model), message(`Registration saved. Enable ${submitted.provider} to use this model.`),
                leaveButton('Open provider settings', () => owner.go('providers', 'cloud/' + submitted.provider), p.api));
              return;
            }
          }
          if (matches.length !== 1) throw new Error('The exact cloud model registration was not returned in Available models.');
          owner.go('models', modelKey(matches[0]), 'available', '', '');
          return;
        } catch (reason) { error = reason; }
      }
      if (!owner.current()) return;
      owner.root.replaceChildren(el('h2', {}, submitted.model), facts([['Provider', submitted.registry], ['Registration status', status || 'Not confirmed']]),
        message(completed ? 'The model was added, but its current details could not be loaded.' : result?.message || 'The cloud model registration was not confirmed.', 'warning'),
        ...(error ? [problem(error)] : []), ...(result?.nodes || []).filter(item => item.error).map(item => message(item.error, 'error')),
        text('Inspect Available models before adding this model again. Registration is never replayed automatically.', 'muted'),
        leaveButton('Inspect Available models', () => owner.go('models', undefined, 'available', '', ''), p.api));
      return;
    }
    if (error || !result?.id) {
      owner.root.append(el('h2', {}, model.api_id), facts([['Provider', submitted.provider || model.provider], ['Nodes', submitted.nodes?.join(', ') || 'Cloud registration']]), problem(error || new Error('The coordinator did not return a deployment identity. Inspect Downloads before submitting again.')), leaveButton('Inspect Downloads', () => p.go('workloads', undefined, 'downloads'), p.api));
      if (manualPreview && error?.status === 409 && !error.uncertain && !error.mutation_applied) {
        owner.root.append(leaveButton('Back to import', back, p.api));
      }
      return;
    }
    await inspectDeployment(owner, result.id, result);
  });
  file.addEventListener('change', () => { if (!busy && !blocked) void loadTargets(); });
  if (model.is_cloud) return;
  await loadChoices();
}
