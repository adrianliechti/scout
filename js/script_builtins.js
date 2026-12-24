// Builtin functions that are written in JavaScript (script_builtins.go): those
// that call functions of scripts for each element, and small ones that do
// little if they get what they mostly do. The compilers can have the former's
// functions in place of their calls then, and all of it in that of the builtin.
//
// What they need of the engine has names that begin with $:
//
//	$object(x)         ToObject(x)
//	$length(o)         LengthOfArrayLike(o)
//	$callable(f)       throws if f is no function
//	$call(f, t, ...a)  Call(f, t, a)
//	$define(o, k, v)   CreateDataPropertyOrThrow(o, k, v)
//
// and those of builtinHelpers. A loop with for (const [k, v] of ...) goes through
// what $map or $set returns. Functions whose own name begins with $ are for
// builtins in Go (callJS).
"use strict";
({
	every(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = 0; k < n; k++) {
			if (k in o && !$call(callback, thisArg, o[k], k, o)) return false;
		}
		return true;
	},
	some(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = 0; k < n; k++) {
			if (k in o && $call(callback, thisArg, o[k], k, o)) return true;
		}
		return false;
	},
	"Map.forEach"(callback, thisArg) {
		for (const [k, v] of $map(this, callback)) $call(callback, thisArg, v, k, this);
	},
	"Set.forEach"(callback, thisArg) {
		for (const [k, v] of $set(this, callback)) $call(callback, thisArg, v, k, this);
	},
	forEach(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = 0; k < n; k++) {
			if (k in o) $call(callback, thisArg, o[k], k, o);
		}
	},
	map(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		const a = $species(o, n);
		for (let k = 0; k < n; k++) {
			if (k in o) $define(a, k, $call(callback, thisArg, o[k], k, o));
		}
		return a;
	},
	filter(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		const a = $species(o, 0);
		let to = 0;
		for (let k = 0; k < n; k++) {
			if (k in o) {
				const v = o[k];
				if ($call(callback, thisArg, v, k, o)) $define(a, to++, v);
			}
		}
		return a;
	},
	find(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = 0; k < n; k++) {
			const v = o[k];
			if ($call(callback, thisArg, v, k, o)) return v;
		}
	},
	findIndex(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = 0; k < n; k++) {
			if ($call(callback, thisArg, o[k], k, o)) return k;
		}
		return -1;
	},
	findLast(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = n - 1; k >= 0; k--) {
			const v = o[k];
			if ($call(callback, thisArg, v, k, o)) return v;
		}
	},
	findLastIndex(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		for (let k = n - 1; k >= 0; k--) {
			if ($call(callback, thisArg, o[k], k, o)) return k;
		}
		return -1;
	},
	flatMap(callback, thisArg) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		const a = $species(o, 0);
		let to = 0;
		for (let k = 0; k < n; k++) {
			if (k in o) to = $flatten(a, $call(callback, thisArg, o[k], k, o), to);
		}
		return a;
	},
	reduce(callback, initial) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		let k = 0, value = initial;
		if (arguments.length < 2) {
			while (k < n && !(k in o)) k++;
			if (k >= n) $emptyReduce();
			value = o[k++];
		}
		for (; k < n; k++) {
			if (k in o) value = $call(callback, undefined, value, o[k], k, o);
		}
		return value;
	},
	reduceRight(callback, initial) {
		const o = $object(this), n = $length(o);
		$callable(callback);
		let k = n - 1, value = initial;
		if (arguments.length < 2) {
			while (k >= 0 && !(k in o)) k--;
			if (k < 0) $emptyReduce();
			value = o[k--];
		}
		for (; k >= 0; k--) {
			if (k in o) value = $call(callback, undefined, value, o[k], k, o);
		}
		return value;
	},

	// These leave what takes long, and arguments that are not the usual ones, to
	// Go.
	indexOf(x, from) {
		const o = $object(this), n = $length(o);
		if (arguments.length > 1 || n > 16) return $indexOf(o, n, x, from);
		for (let k = 0; k < n; k++) {
			if (k in o && o[k] === x) return k;
		}
		return -1;
	},
	includes(x, from) {
		const o = $object(this), n = $length(o);
		if (arguments.length > 1 || n > 16 || x !== x) return $includes(o, n, x, from);
		for (let k = 0; k < n; k++) {
			if (o[k] === x) return true;
		}
		return false;
	},
	at(i) {
		const o = $object(this), n = $length(o);
		if (typeof i !== "number" || (i | 0) !== i) return $at(o, n, i);
		const k = i < 0 ? n + i : i;
		if (k >= 0 && k < n) return o[k];
	},
	"String.at"(i) {
		if (typeof this !== "string" || typeof i !== "number" || (i | 0) !== i) return $stringAt(this, i);
		const k = i < 0 ? this.length + i : i;
		if (k >= 0 && k < this.length) return this[k];
	},
	"String.charAt"(i) {
		if (typeof this !== "string" || typeof i !== "number" || (i | 0) !== i) return $charAt(this, i);
		return i >= 0 && i < this.length ? this[i] : "";
	},
	parseInt(s, radix) {
		if (typeof s === "number" && (radix === undefined || radix === 10)) {
			if ((s | 0) === s || s >= 1 && s < 0x80000000 || s <= -1 && s > -0x80000000) return s | 0;
		}
		return $parseInt(s, radix);
	},

	// $mergeSort sorts the array list, which no script has, and returns it or
	// another one with the result.
	$mergeSort(list, compare) {
		const n = list.length, run = 8;
		for (let lo = 0; lo < n; lo += run) {
			const hi = lo + run < n ? lo + run : n;
			for (let i = lo + 1; i < hi; i++) {
				const x = list[i];
				let k = i;
				for (; k > lo && +$call(compare, undefined, x, list[k - 1]) < 0; k--) list[k] = list[k - 1];
				list[k] = x;
			}
		}
		if (n <= run) return list;
		let from = list, to = $copy(list);
		for (let width = run; width < n; width *= 2) {
			for (let lo = 0; lo < n; lo += 2 * width) {
				const mid = lo + width < n ? lo + width : n, hi = mid + width < n ? mid + width : n;
				let i = lo, j = mid, k = lo;
				if (mid < hi && +$call(compare, undefined, from[mid], from[mid - 1]) < 0) {
					while (i < mid && j < hi) {
						const x = from[i], y = from[j];
						if (+$call(compare, undefined, y, x) < 0) {
							to[k++] = y;
							j++;
						} else {
							to[k++] = x;
							i++;
						}
					}
				}
				while (i < mid) to[k++] = from[i++];
				while (j < hi) to[k++] = from[j++];
			}
			const done = to;
			to = from;
			from = done;
		}
		return from;
	},
})
