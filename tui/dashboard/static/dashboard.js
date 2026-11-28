(() => {
  const palette = window.d3?.schemeTableau10 ?? ['#58d6c2', '#8b9cff', '#f0ad68', '#d98ab7', '#76c4e2', '#a7cf71', '#d78276', '#b19be0', '#e0cb75', '#78c7ab'];
  const formatMoney = value => value.toLocaleString(undefined, {minimumFractionDigits: 2, maximumFractionDigits: 2});
  const formatPercent = value => `${value.toLocaleString(undefined, {maximumFractionDigits: 1})}%`;
  let sectorMetric = 'daily';
  let mapTab = 'sector';

  function drawHoldings(data) {
    const node = document.querySelector('#holdings-chart');
    if (!node || !window.d3) return;
    const width = Math.max(220, node.clientWidth || 280);
    const height = node.clientHeight || 260;
    const radius = Math.min(width, height) / 2 - 5;
    const chart = d3.select(node);
    chart.selectAll('*').remove();
    chart.attr('viewBox', `0 0 ${width} ${height}`);

    const rows = data.rows.filter(row => Math.abs(row.base) > 0);
    const colors = d3.scaleOrdinal(rows.map(row => row.symbol), palette);
    const legend = document.querySelectorAll('.holding-legend li[data-symbol]');
    legend.forEach(item => item.style.setProperty('--legend-color', colors(item.dataset.symbol)));
    if (!rows.length) return;

    const center = chart.append('g').attr('transform', `translate(${width / 2},${height / 2})`);
    const arc = d3.arc().innerRadius(radius * .69).outerRadius(radius).cornerRadius(3);
    const slices = d3.pie().sort(null).value(row => Math.abs(row.base))(rows);
    center.selectAll('path').data(slices).join('path')
      .attr('d', arc)
      .attr('fill', item => colors(item.data.symbol))
      .append('title').text(item => `${item.data.symbol}: ${item.data.base > 0 ? '+' : ''}${formatMoney(item.data.base)} ${data.base}`);

    center.append('text').attr('class', 'donut-center-value').attr('y', -2)
      .text(formatMoney(data.gross));
    center.append('text').attr('class', 'donut-center-label').attr('y', 17).text(`GROSS ${data.base}`);
  }

  function drawTreemap(selector, items, nameKey, data) {
    const node = document.querySelector(selector);
    if (!node || !window.d3) return;
    const width = Math.max(280, node.clientWidth || 420);
    const height = node.clientHeight || 276;
    const chart = d3.select(node);
    chart.selectAll('*').remove();
    chart.attr('viewBox', `0 0 ${width} ${height}`);
    if (!items.length) return;

    const root = d3.hierarchy({children: items}).sum(item => item.exposure ?? 0);
    d3.treemap().size([width, height]).padding(4).round(true)(root);
    const tiles = chart.selectAll('g').data(root.leaves()).join('g')
      .attr('transform', item => `translate(${item.x0},${item.y0})`);
    tiles.append('rect').attr('class', 'sector-tile')
      .attr('width', item => item.x1 - item.x0)
      .attr('height', item => item.y1 - item.y0)
      .attr('fill', item => sectorMetric === 'cost' ? item.data.cost_color || '#344153' : item.data.color || '#344153');
    tiles.append('title').text(item => {
      const available = sectorMetric === 'cost' ? item.data.cost_available : item.data.available;
      const value = sectorMetric === 'cost' ? item.data.cost_change : item.data.change;
      const change = available
        ? sectorMetric === 'cost' ? `${value > 0 ? '+' : ''}${formatMoney(value)} ${data.base}` : `${value > 0 ? '+' : ''}${value.toFixed(2)}%`
        : sectorMetric === 'cost' ? 'Gain vs. cost unavailable' : 'Daily change unavailable';
      return `${item.data[nameKey]}: ${change}, ${formatPercent(item.data.exposure)} exposure`;
    });
    tiles.filter(item => item.x1 - item.x0 > 105 && item.y1 - item.y0 > 56).each(function (item) {
      const group = d3.select(this);
      const maxChars = Math.max(8, Math.floor((item.x1 - item.x0 - 18) / 7));
      const valueName = item.data[nameKey];
      const name = valueName.length > maxChars ? `${valueName.slice(0, maxChars - 1)}…` : valueName;
      group.append('text').attr('class', 'sector-label').attr('fill', item.data.text_color || '#fff').attr('x', 12).attr('y', 24).text(name);
      const available = sectorMetric === 'cost' ? item.data.cost_available : item.data.available;
      const value = sectorMetric === 'cost' ? item.data.cost_change : item.data.change;
      const details = available
        ? `${sectorMetric === 'cost' ? `${value > 0 ? '+' : ''}${formatMoney(value)} ${data.base}` : `${value > 0 ? '+' : ''}${value.toFixed(2)}%`}  ·  ${formatPercent(item.data.exposure)}`
        : `Unavailable  ·  ${formatPercent(item.data.exposure)}`;
      const textColor = sectorMetric === 'cost' ? item.data.cost_text_color : item.data.text_color;
      group.selectAll('text').attr('fill', textColor || '#fff');
      group.append('text').attr('class', 'sector-subtitle').attr('fill', textColor || '#fff').attr('x', 12).attr('y', 43).text(details);
    });
  }

  function readData() {
    const node = document.querySelector('#dashboard-data');
    if (!node) return null;
    try {
      return JSON.parse(node.textContent);
    } catch {
      return null;
    }
  }

  function renderCharts() {
    const data = readData();
    if (!data || !window.d3) return;
    drawHoldings(data);
    drawTreemap('#sector-chart', data.sectors, 'name', data);
    drawTreemap('#ticker-chart', data.rows, 'symbol', data);
  }

  function updateSectorMetric() {
    const panel = document.querySelector('.sector-panel');
    const data = readData();
    if (!panel || !data) return;
    const isCost = sectorMetric === 'cost';
    panel.querySelector('#sector-chart').setAttribute('aria-label', isCost ? 'Sector gain versus cost treemap' : 'Sector daily performance treemap');
    panel.querySelector('#ticker-chart').setAttribute('aria-label', isCost ? 'Ticker gain versus cost treemap' : 'Ticker daily performance treemap');
    panel.querySelector('[data-scale-label]').textContent = isCost
      ? 'Color scale uses return vs. cost'
      : 'Daily scale';
    panel.querySelector('[data-sector-note]').textContent = isCost
      ? `Tile area shows gross exposure. Values show unrealized gain or loss in ${data.base}; colors show return versus cost.`
      : 'Tile area shows gross exposure. Daily change uses current quantities and FX.';
    panel.querySelectorAll('.sector-row').forEach(row => {
      const color = row.dataset[isCost ? 'costColor' : 'dailyColor'];
      row.querySelector('strong').textContent = row.dataset[isCost ? 'cost' : 'daily'];
      row.querySelector('strong').style.color = color;
      row.querySelector('.sector-swatch').style.background = color;
    });
    const selector = document.querySelector(`input[name="sector-metric"][value="${sectorMetric}"]`);
    if (selector) selector.checked = true;
  }

  function updateMapTab() {
    const isTicker = mapTab === 'ticker';
    document.querySelector('#sector-view').hidden = isTicker;
    document.querySelector('#ticker-view').hidden = !isTicker;
    document.querySelectorAll('[data-map-tab]').forEach(tab => {
      const selected = tab.dataset.mapTab === mapTab;
      tab.setAttribute('aria-selected', String(selected));
      tab.tabIndex = selected ? 0 : -1;
    });
    document.querySelector('.sector-legend').setAttribute('aria-label', isTicker ? 'Ticker values' : 'Sector values');
    document.querySelectorAll('.sector-row').forEach(row => {
      row.hidden = isTicker ? !row.classList.contains('ticker-row') : row.classList.contains('ticker-row');
    });
    renderCharts();
  }

  let active;
  const connectionLabel = {
    pending: 'Live updates pending',
    live: 'Live updates connected',
    reconnecting: 'Reconnecting to live updates'
  };

  function showConnectionState(panel, state) {
    const node = panel.querySelector('.connection-status');
    if (!node) return;
    node.textContent = connectionLabel[state];
    node.classList.toggle('is-live', state === 'live');
    node.classList.toggle('is-reconnecting', state === 'reconnecting');
  }

  function updateOptions(data) {
    const select = document.querySelector('#scope');
    if (!select) return;
    const options = [['__all', 'All holdings'], ...data.lists.map(name => [`list:${name}`, name])];
    const matches = options.length === select.options.length && options.every(([value, label], index) => {
      const existing = select.options[index];
      return existing.value === value && existing.text === label;
    });
    const selected = select.value;
    if (!matches) {
      select.replaceChildren(...options.map(([value, label]) => new Option(label, value)));
    }
    if (!options.some(([value]) => value === selected)) {
      select.value = data.scope;
    } else if (!matches) {
      select.value = selected;
    }
  }

  function updateDashboard() {
    const panel = document.querySelector('#portfolio');
    const data = readData();
    if (!panel || !data) return;
    updateOptions(data);
    const url = new URL(location.href);
    if (data.scope === '__all') url.searchParams.delete('scope');
    else url.searchParams.set('scope', data.scope);
    url.searchParams.delete('refresh');
    if (url.href !== location.href) history.replaceState(history.state, '', url);
    updateSectorMetric();
    updateMapTab();
    if (!window.EventSource) return;

    if (active?.url === data.stream) {
      active.panel = panel;
      showConnectionState(panel, active.state);
      return;
    }
    const state = active?.state === 'reconnecting' ? 'reconnecting' : 'pending';
    active?.source.close();
    const source = new EventSource(data.stream);
    const stream = {source, panel, url: data.stream, state};
    active = stream;
    showConnectionState(panel, stream.state);

    function current() {
      return active === stream && stream.panel.isConnected;
    }

    source.onopen = () => {
      if (!current()) return;
      stream.state = 'live';
      showConnectionState(stream.panel, stream.state);
    };
    source.onerror = () => {
      if (!current()) return;
      stream.state = 'reconnecting';
      showConnectionState(stream.panel, stream.state);
    };
    source.addEventListener('portfolio', event => {
      if (!current()) return;
      stream.panel.innerHTML = event.data;
      updateDashboard();
    });
  }

  document.addEventListener('DOMContentLoaded', updateDashboard);
  document.addEventListener('htmx:afterSwap', updateDashboard);
  document.addEventListener('change', event => {
    if (event.target.matches('#scope')) event.target.form.requestSubmit();
    if (event.target.matches('input[name="sector-metric"]')) {
      sectorMetric = event.target.value;
      updateSectorMetric();
      renderCharts();
    }
  });
  document.addEventListener('click', event => {
    if (!event.target.matches('[data-map-tab]')) return;
    mapTab = event.target.dataset.mapTab;
    updateMapTab();
  });
  document.addEventListener('keydown', event => {
    if (!event.target.matches('[data-map-tab]')) return;
    const tabs = [...document.querySelectorAll('[data-map-tab]')];
    const index = tabs.indexOf(event.target);
    const next = event.key === 'ArrowRight' ? tabs[(index + 1) % tabs.length]
      : event.key === 'ArrowLeft' ? tabs[(index - 1 + tabs.length) % tabs.length]
        : event.key === 'Home' ? tabs[0]
          : event.key === 'End' ? tabs[tabs.length - 1]
            : null;
    if (!next) return;
    event.preventDefault();
    next.focus();
    next.click();
  });
  window.addEventListener('resize', () => window.requestAnimationFrame(renderCharts));
})();
