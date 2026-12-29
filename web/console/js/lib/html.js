import { h, Fragment } from "../../vendor/preact.module.js";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "../../vendor/hooks.module.js";
import htm from "../../vendor/htm.module.js";

export { h, Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState };
export const html = htm.bind(h);

function kebab(key) {
  return String(key).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
}

function mapProps(props) {
  if (!props) return null;
  const out = {};
  for (const key of Object.keys(props)) {
    const value = props[key];
    if (key === "text") continue;
    if (key === "dataset") {
      if (value) {
        for (const dk of Object.keys(value)) {
          const dv = value[dk];
          if (dv !== null && dv !== undefined) out["data-" + kebab(dk)] = String(dv);
        }
      }
      continue;
    }
    if (key === "disabled" || key === "checked" || key === "hidden" || key === "selected" || key === "multiple") {
      out[key] = Boolean(value);
      continue;
    }
    if (key === "readonly") {
      out.readOnly = Boolean(value);
      continue;
    }
    if (value === null || value === undefined || value === false) continue;
    if (key === "class") {
      out.class = value;
      continue;
    }
    if (key.startsWith("on") && typeof value === "function") {
      const name = key.slice(2);
      out["on" + (name[0] >= "A" && name[0] <= "Z" ? name : name[0].toUpperCase() + name.slice(1))] = value;
      continue;
    }
    if (key === "colspan") {
      out.colSpan = value;
      continue;
    }
    if (key === "rowspan") {
      out.rowSpan = value;
      continue;
    }
    if (key === "value") {
      out.value = value === null || value === undefined ? "" : value;
      continue;
    }
    out[key] = value;
  }
  return out;
}

function flatten(list, out) {
  for (const item of list) {
    if (item === null || item === undefined || item === false) continue;
    if (Array.isArray(item)) flatten(item, out);
    else out.push(item);
  }
  return out;
}

export function e(tag, props, ...children) {
  const mapped = mapProps(props);
  if (props && Object.prototype.hasOwnProperty.call(props, "text")) {
    const text = props.text;
    if (text !== null && text !== undefined && text !== false) {
      children = [String(text), ...children];
    }
  }
  return h(tag, mapped, ...flatten(children, []));
}

export function svgEl(tag, attrs, ...children) {
  return e(tag, attrs, ...children);
}
