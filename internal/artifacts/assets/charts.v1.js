/*
 * Chart.js and Mermaid in Studio's colours, for artifacts: /_studio/charts.v1.js.
 * Load it after the library and theme.v1.css. It sets Chart.js's defaults (text, grid, fonts and
 * the series colours --chart-1 to --chart-8, in order) and starts Mermaid with a theme read from
 * the same variables. Charts made before it loads keep their own colours.
 * This file never changes once shipped.
 */
;(function () {
  var css = getComputedStyle(document.documentElement)
  function v(name, fallback) {
    var value = css.getPropertyValue(name).trim()
    return value || fallback
  }
  var series = []
  for (var i = 1; i <= 8; i++) series.push(v("--chart-" + i, "#008ba0"))
  var fg = v("--fg", "#172024")
  var muted = v("--muted-fg", "#56636b")
  var grid = v("--grid", "#e3e8ea")
  var sans = v("--font-sans", "system-ui, sans-serif")
  var dark = v("color-scheme", "light") === "dark"

  window.StudioChartColors = series

  var Chart = window.Chart
  if (Chart && Chart.defaults) {
    var d = Chart.defaults
    d.color = muted
    d.borderColor = grid
    d.font.family = sans
    d.font.size = 12
    d.maintainAspectRatio = false
    d.elements.line.borderWidth = 2
    d.elements.line.tension = 0.25
    d.elements.point.radius = 0
    d.elements.point.hoverRadius = 4
    d.elements.bar.borderRadius = 4
    d.plugins.legend.labels.boxWidth = 10
    d.plugins.legend.labels.boxHeight = 10
    d.plugins.tooltip.backgroundColor = v("--card", "#ffffff")
    d.plugins.tooltip.titleColor = fg
    d.plugins.tooltip.bodyColor = fg
    d.plugins.tooltip.borderColor = v("--border", "#bfc8cc")
    d.plugins.tooltip.borderWidth = 1
    d.plugins.tooltip.mode = "index"
    d.plugins.tooltip.intersect = false
    // Each dataset without colours of its own takes the next series colour, in order.
    Chart.register({
      id: "studioColors",
      beforeUpdate: function (chart) {
        var sets = chart.config.data.datasets || []
        var type = chart.config.type
        sets.forEach(function (set, n) {
          var c = series[n % series.length]
          if (type === "pie" || type === "doughnut" || type === "polarArea") {
            if (!set.backgroundColor) {
              set.backgroundColor = (set.data || []).map(function (_, j) {
                return series[j % series.length]
              })
              set.borderColor = v("--card", "#ffffff")
              set.borderWidth = 2
            }
            return
          }
          if (!set.borderColor) set.borderColor = c
          if (!set.backgroundColor) set.backgroundColor = c
        })
      },
    })
  }

  var mermaid = window.mermaid
  if (mermaid && mermaid.initialize) {
    mermaid.initialize({
      startOnLoad: true,
      securityLevel: "strict",
      theme: "base",
      fontFamily: sans,
      themeVariables: {
        darkMode: dark,
        background: v("--card", "#ffffff"),
        fontFamily: sans,
        primaryColor: v("--muted", "#eef1f2"),
        primaryTextColor: fg,
        primaryBorderColor: v("--primary", "#0f7686"),
        lineColor: muted,
        secondaryColor: v("--accent", "#e8edef"),
        tertiaryColor: v("--card", "#ffffff"),
        textColor: fg,
        noteBkgColor: v("--warning-bg", "#fbf1dc"),
        noteTextColor: fg,
      },
    })
  }
})()
