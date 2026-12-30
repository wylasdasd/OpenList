package static

import "strings"

const subMenuScriptMarker = "data-openlist-sub-menu-script"

const subMenuScript = `<script data-openlist-sub-menu-script="1">
(function () {
  var MARKER = 'data-openlist-sub-menu';
  var ICON_PATHS = '<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"></path>' +
    '<path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"></path>';

  function getBasePath() {
    var bp = (window.OPENLIST_CONFIG && window.OPENLIST_CONFIG.base_path) || '';
    if (!bp) {
      var idx = window.location.pathname.indexOf('/@manage');
      if (idx > 0) bp = window.location.pathname.slice(0, idx);
    }
    bp = String(bp).replace(/\/+$/, '');
    return bp === '/' ? '' : bp;
  }

  function findRowAndList(anchor) {
    var row = anchor;
    if (anchor.parentElement && anchor.parentElement.children.length === 1 && anchor.parentElement.parentElement) {
      row = anchor.parentElement;
    }
    return { row: row, list: row.parentElement };
  }

  function getHrefPath(anchor) {
    try {
      return new URL(anchor.getAttribute('href') || '', window.location.origin).pathname;
    } catch (_) {
      return anchor.getAttribute('href') || '';
    }
  }

  function pickTemplateRow(list, fallbackRow) {
    var preferred = ['/@manage/about', '/@manage/backup-restore', '/@manage/metas', '/@manage/storages', '/@manage/users'];
    var curPath = window.location.pathname.replace(/\/+$/, '');
    var candidates = [];
    for (var i = 0; i < list.children.length; i++) {
      var child = list.children[i];
      if (child.getAttribute && child.getAttribute(MARKER) === '1') continue;
      var a = child.tagName === 'A' ? child : (child.querySelector ? child.querySelector('a[href]') : null);
      if (!a) continue;
      var p = getHrefPath(a).replace(/\/+$/, '');
      if (!p || p.indexOf('/@manage') === -1) continue;
      if (p !== curPath) {
        candidates.push({ row: child, path: p });
      }
    }
    for (var k = 0; k < preferred.length; k++) {
      for (var c = 0; c < candidates.length; c++) {
        if (candidates[c].path.slice(-preferred[k].length) === preferred[k]) {
          return candidates[c].row;
        }
      }
    }
    return candidates.length > 0 ? candidates[0].row : fallbackRow;
  }

  function replaceLabelText(root, label) {
    var walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, null);
    var node;
    var replaced = false;
    while ((node = walker.nextNode())) {
      if (node.nodeValue && node.nodeValue.trim().length > 0) {
        if (!replaced) {
          node.nodeValue = label;
          replaced = true;
        } else {
          node.nodeValue = '';
        }
      }
    }
    if (!replaced) {
      var span = document.createElement('span');
      span.textContent = label;
      root.appendChild(span);
    }
  }

  function replaceSvgIcon(anchor) {
    var oldSvg = anchor.querySelector('svg');
    if (!oldSvg) return;
    var ns = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(ns, 'svg');
    ['class', 'style', 'width', 'height', 'color'].forEach(function (attr) {
      var v = oldSvg.getAttribute(attr);
      if (v !== null) svg.setAttribute(attr, v);
    });
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', '2');
    svg.setAttribute('stroke-linecap', 'round');
    svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true');
    svg.innerHTML = ICON_PATHS;
    if (oldSvg.parentNode) oldSvg.parentNode.replaceChild(svg, oldSvg);
  }

  function ensureSubMenu() {
    if (window.location.pathname.indexOf('/@manage') === -1) return;
    var basePath = getBasePath();
    var targetUrl = basePath + '/@sub-admin';
    var anchors = document.querySelectorAll('a[href$="/@manage/about"], a[href$="/@manage/backup-restore"], a[href$="/@manage/metas"]');
    if (!anchors.length) return;

    var seenLists = [];
    for (var i = 0; i < anchors.length; i++) {
      var info = findRowAndList(anchors[i]);
      if (!info.list || seenLists.indexOf(info.list) !== -1) continue;
      seenLists.push(info.list);
      if (info.list.querySelector('[' + MARKER + '="1"]')) continue;

      var aboutAnchor = info.list.querySelector('a[href$="/@manage/about"]');
      var aboutRow = aboutAnchor ? findRowAndList(aboutAnchor).row : null;
      var aboutText = aboutAnchor ? (aboutAnchor.textContent || '').trim() : '';
      var isZh = /[\u4e00-\u9fa5]/.test(aboutText) || /^zh/i.test(navigator.language || '');
      var label = isZh ? '订阅中转' : 'Sub Proxy';

      var templateRow = pickTemplateRow(info.list, info.row);
      var clone = templateRow.cloneNode(true);
      clone.setAttribute(MARKER, '1');

      var link = clone.tagName === 'A' ? clone : clone.querySelector('a[href]');
      if (!link) continue;
      link.setAttribute('href', targetUrl);
      link.removeAttribute('aria-current');
      link.removeAttribute('title');
      link.setAttribute('title', label);
      replaceSvgIcon(link);
      replaceLabelText(link, label);
      link.addEventListener('click', function (e) {
        e.preventDefault();
        e.stopPropagation();
        window.location.href = targetUrl;
      });

      if (aboutRow && aboutRow.parentElement === info.list) {
        info.list.insertBefore(clone, aboutRow);
      } else {
        info.list.appendChild(clone);
      }
    }
  }

  var scheduled = false;
  function schedule() {
    if (scheduled) return;
    scheduled = true;
    requestAnimationFrame(function () {
      scheduled = false;
      ensureSubMenu();
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', schedule);
  } else {
    schedule();
  }
  window.addEventListener('popstate', schedule);
  window.addEventListener('hashchange', schedule);
  new MutationObserver(schedule).observe(document.documentElement, { childList: true, subtree: true });
})();
</script>`

// injectSubMenuScript inserts a small script into the manage/index HTML so the
// /@manage sidebar includes a native-styled link to /@sub-admin.
func injectSubMenuScript(html string) string {
	if strings.Contains(html, subMenuScriptMarker) {
		return html
	}
	if idx := strings.LastIndex(strings.ToLower(html), "</body>"); idx != -1 {
		return html[:idx] + subMenuScript + "\n" + html[idx:]
	}
	return html + "\n" + subMenuScript
}
