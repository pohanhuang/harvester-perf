// Executes the emitted page script with a small DOM/Plotly boundary double.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const html = fs.readFileSync(process.argv[2], 'utf8');
assert.ok(!html.includes('<details'), 'charts must not be behind toggles');
const charts = new Map();
for (const match of html.matchAll(/<div class="chart" id="([^"]+)"><\/div>/g)) {
  charts.set(match[1], {on(name, callback) { assert.equal(name, 'plotly_click'); this.click = callback; }});
}
assert.ok(charts.size > 0, 'page has no charts');
const plotted = new Set();
let opened;
const context = {
  document: {getElementById(id) { assert.ok(charts.has(id), id); return charts.get(id); }},
  Plotly: {
    newPlot(id, data, layout) {
      assert.ok(!plotted.has(id), 'chart initialized twice');
      assert.ok(data.length > 0);
      assert.equal(layout.xaxis.type, 'category');
      assert.ok(layout.title.text, 'chart has no title');
      for (const trace of data) {
        assert.equal(trace.x.length, trace.y.length);
        assert.equal(trace.x.length, trace.customdata.length);
      }
      assert.ok(data.some(t => t.y.some(y => y !== null && Number.isFinite(y))));
      plotted.add(id);
    },
  },
  window: {open(...args) { opened = args; }},
};
const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)];
assert.equal(scripts.length, 1);
vm.runInNewContext(scripts[0][1], context);
assert.equal(plotted.size, charts.size, 'not every chart was drawn on load');
for (const chart of charts.values()) {
  chart.click({points: [{customdata: 'https://example.test/run/1'}]});
  assert.deepEqual(opened, ['https://example.test/run/1', '_blank', 'noopener']);
}
console.log(`${charts.size} charts drawn on load; run links verified`);
