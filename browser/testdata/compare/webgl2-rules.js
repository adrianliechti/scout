// WebGL 2's rules, one group after the other: what Chrome allows, and the
// errors it reports.
(async () => {
  const groups = {
    'stencil, attachments': async () => {
      const out=[];
      for (const v of ['webgl','webgl2']) {
        const c=document.createElement('canvas'); const g=c.getContext(v,{stencil:true});
        const p=g.createProgram(); for (const [t,s] of [[g.VERTEX_SHADER,'void main(){gl_Position=vec4(0);gl_PointSize=1.;}'],[g.FRAGMENT_SHADER,'void main(){gl_FragColor=vec4(1);}']]) {const x=g.createShader(t);g.shaderSource(x,s);g.compileShader(x);g.attachShader(p,x);}
        g.linkProgram(p); g.useProgram(p);
        g.stencilMaskSeparate(g.FRONT,1); g.drawArrays(g.POINTS,0,1); out.push(v+' mismatch, test off '+g.getError());
        g.enable(g.STENCIL_TEST); g.drawArrays(g.POINTS,0,1); out.push(v+' mismatch, test on '+g.getError());
        const c2=document.createElement('canvas'); const h=c2.getContext(v,{stencil:false}); 
        const t=g.createTexture(); g.bindTexture(g.TEXTURE_2D,t); g.texImage2D(g.TEXTURE_2D,0,g.RGBA,0,0,0,g.RGBA,g.UNSIGNED_BYTE,null); g.generateMipmap(g.TEXTURE_2D); out.push(v+' zero mip '+g.getError());
        const f=g.createFramebuffer(); g.bindFramebuffer(g.FRAMEBUFFER,f); const t2=g.createTexture(); g.bindTexture(g.TEXTURE_2D,t2); g.texImage2D(g.TEXTURE_2D,0,g.RGBA,4,4,0,g.RGBA,g.UNSIGNED_BYTE,null);
        g.framebufferTexture2D(g.FRAMEBUFFER,g.COLOR_ATTACHMENT0,g.TEXTURE_2D,t2,0); g.drawArrays(g.POINTS,0,1); out.push(v+' mismatch, no stencil buffer '+g.getError());
        for (const a of [1,7,8,15,31,32]) { g.framebufferTexture2D(g.FRAMEBUFFER,g.COLOR_ATTACHMENT0+a,g.TEXTURE_2D,t2,0); out.push(v+' attach '+a+' '+g.getError()+' '+g.checkFramebufferStatus(g.FRAMEBUFFER)); }
        g.framebufferTexture2D(g.FRAMEBUFFER,g.COLOR_ATTACHMENT0,g.TEXTURE_2D,t2,14); out.push(v+' level 14 '+g.getError());
        if (v=='webgl') { const e=g.getExtension('WEBGL_draw_buffers'); if(e){ g.framebufferTexture2D(g.FRAMEBUFFER,g.COLOR_ATTACHMENT0+1,g.TEXTURE_2D,t2,0); out.push('twice '+g.getError()+' '+g.checkFramebufferStatus(g.FRAMEBUFFER)); } }
      }
      return out.join('\n');
    },
    'depth without data': async () => {
      const out=[]; const c=document.createElement('canvas'); c.width=c.height=8; const g=c.getContext('webgl2');
      const vs='#version 300 es\nin vec2 p;out vec2 t;void main(){t=p*.5+.5;gl_Position=vec4(p,0,1);}';
      const fs='#version 300 es\nprecision highp float;uniform highp sampler2D s;in vec2 t;out vec4 o;void main(){o=texture(s,t);}';
      const p=g.createProgram(); for (const [t,s] of [[g.VERTEX_SHADER,vs],[g.FRAGMENT_SHADER,fs]]) {const x=g.createShader(t);g.shaderSource(x,s);g.compileShader(x);g.attachShader(p,x);} g.linkProgram(p);g.useProgram(p);
      const b=g.createBuffer();g.bindBuffer(g.ARRAY_BUFFER,b);g.bufferData(g.ARRAY_BUFFER,new Float32Array([-1,-1,3,-1,-1,3]),g.STATIC_DRAW);g.enableVertexAttribArray(0);g.vertexAttribPointer(0,2,g.FLOAT,false,0,0);
      function draw(n){g.drawArrays(g.TRIANGLES,0,3);const d=new Uint8Array(4);g.readPixels(2,2,1,1,g.RGBA,g.UNSIGNED_BYTE,d);out.push(n+' '+[...d]+' '+g.getError());}
      for (const [i,f,k] of [['DEPTH_COMPONENT16','DEPTH_COMPONENT','UNSIGNED_SHORT'],['DEPTH_COMPONENT24','DEPTH_COMPONENT','UNSIGNED_INT'],['DEPTH_COMPONENT32F','DEPTH_COMPONENT','FLOAT'],['DEPTH24_STENCIL8','DEPTH_STENCIL','UNSIGNED_INT_24_8']]) {
       for (const way of ['image','storage','partial']) {
       const t=g.createTexture();g.bindTexture(g.TEXTURE_2D,t);g.texParameteri(g.TEXTURE_2D,g.TEXTURE_MIN_FILTER,g.NEAREST);g.texParameteri(g.TEXTURE_2D,g.TEXTURE_MAG_FILTER,g.NEAREST);
       if (way=='storage') g.texStorage2D(g.TEXTURE_2D,1,g[i],4,4); else g.texImage2D(g.TEXTURE_2D,0,g[i],4,4,0,g[f],g[k],null);
       if (way=='partial') { const a=k=='UNSIGNED_SHORT'?new Uint16Array(1):k=='FLOAT'?new Float32Array(1):new Uint32Array(1); g.texSubImage2D(g.TEXTURE_2D,0,3,3,1,1,g[f],g[k],a); }
       draw(i+' '+way); }
      }
      return out.join('\n');
    },
    'shaders': async () => {
      const out=[]; const g=document.createElement('canvas').getContext('webgl2'); const h=document.createElement('canvas').getContext('webgl');
      function comp(name,src,v1){const c=v1?h:g;const s=c.createShader(c.FRAGMENT_SHADER);c.shaderSource(s,(v1?'':'#version 300 es\n')+'precision mediump float;\n'+src);c.compileShader(s);out.push(name+': '+c.getShaderParameter(s,c.COMPILE_STATUS)+' '+(c.getShaderInfoLog(s)||'').trim());}
      const H='out vec4 o;\n';
      comp('tern array',H+'void main(){float a[3];float b[3];float c[3]=true?a:b;}');
      comp('tern struct array',H+'struct S{bool a[3];};void main(){S a;S b;S c=true?a:b;}');
      comp('tern struct',H+'struct S{bool a;};void main(){S a;S b;S c=true?a:b;}');
      comp('tern void',H+'void f(){} void main(){true?f():f();}');
      comp('seq array',H+'void main(){float a[3];float b[3]=(true,a);}');
      comp('seq struct array',H+'struct S{bool a[3];};void main(){S a;S c=(true,a);}');
      comp('seq struct array left',H+'struct S{bool a[3];};void main(){S a;bool c=(a,true);}');
      comp('seq struct',H+'struct S{bool a;};void main(){S a;S c=(true,a);}');
      comp('seq void',H+'void f(){} void main(){(f(),f());}');
      comp('seq void left',H+'void f(){} void main(){int a=(f(),1);}');
      comp('seq const',H+'void main(){const float a=(0.0,1.0);}');
      comp('seq size',H+'void main(){float a[(2,3)];}');
      comp('seq const v1','void main(){const float a=(0.0,1.0);}',1);
      comp('seq size v1','void main(){float a[(2,3)];}',1);
      comp('packed',H+'layout(packed) uniform F{vec4 b;};void main(){o=b;}');
      comp('shared',H+'layout(shared) uniform F{vec4 b;};void main(){o=b;}');
      comp('packed global',H+'layout(packed) uniform; uniform F{vec4 b;};void main(){o=b;}');
      comp('packed non-block',H+'layout(packed) uniform vec4 b;void main(){o=b;}');
      for (const [n,s] of [['BlockName','uniform BlockName { vec4 member; };\nvoid f() { BlockName; }'],['BlockName.member','uniform BlockName { vec4 member; };\nvoid f() { BlockName.member; }'],['BlockName[0]','uniform BlockName { vec4 member; };\nvoid f() { BlockName[0]; }'],['Inst','uniform BlockName { vec4 member; } InstanceName;\nvoid f() { InstanceName; }'],['Inst arr','uniform BlockName { vec4 member; } InstanceName[1];\nvoid f() { InstanceName; }'],['Inst arr0','uniform BlockName { vec4 member; } InstanceName[1];\nvoid f() { InstanceName[0]; }'],['Inst par','uniform BlockName { vec4 member; } InstanceName;\nvoid f() { (InstanceName); }'],['Inst eq','uniform BlockName { vec4 member; } InstanceName;\nvoid f() { bool b = InstanceName == InstanceName; }'],['Inst.length','uniform BlockName { vec4 member; } InstanceName[2];\nvoid f() { int b = InstanceName.length(); }'],['Inst comma','uniform BlockName { vec4 member; } InstanceName;\nvoid f() { InstanceName, 1; }']]) comp(n,H+s+'\nvoid main(){f();}');
      comp('struct name','struct S{int a;};void f(){S;}\nvoid main(){f();}');
      for (const n of [256,257,1000,1024,1025]) { const id='a'.repeat(n); comp('ident '+n,H+'void main(){float '+id+'=1.;o=vec4('+id+');}'); comp('v1 ident '+n,'void main(){float '+id+'=1.;gl_FragColor=vec4('+id+');}',1); comp('es1 in 2 ident '+n,'x',0); 
       comp('define '+n,H+'#define '+id+' 1.\nvoid main(){o=vec4('+id+');}');
       const s=g.createShader(g.VERTEX_SHADER);g.shaderSource(s,'attribute vec4 '+id+';void main(){gl_Position='+id+';}');g.compileShader(s);out.push('100 in gl2 '+n+' '+g.getShaderParameter(s,g.COMPILE_STATUS)+' '+g.getShaderInfoLog(s).slice(0,100).trim()); }
      return out.map(x=>x.replace(/a{100,}/g,'aaa')).join('\n');
    },
    'an unlinked program': async () => {
      const out=[]; const g=document.createElement('canvas').getContext('webgl2'); const p=g.createProgram();
      for (const f of ['getActiveUniformBlockName','getActiveUniformBlockParameter','getTransformFeedbackVarying','getActiveUniform','getActiveAttrib']) out.push(f+' '+g[f](p,0,g.UNIFORM_BLOCK_BINDING)+' '+g.getError());
      g.uniformBlockBinding(p,0,0); out.push('binding '+g.getError()); out.push(g.getUniformBlockIndex(p,'x')+' '+g.getError()); out.push(g.getActiveUniforms(p,[0],g.UNIFORM_TYPE)+' '+g.getError()); out.push(g.getUniformIndices(p,['a'])+' '+g.getError()); out.push(g.getFragDataLocation(p,'a')+' '+g.getError());
      return out.join('\n');
    },
    'pictures into every format': async () => {
      const out=[]; const g=document.createElement('canvas').getContext('webgl2');
      const c=document.createElement('canvas'); c.width=c.height=2; const x=c.getContext('2d'); x.fillStyle='rgb(200,100,50)'; x.fillRect(0,0,2,2);
      const F=['R8','R8_SNORM','R16F','R32F','R8UI','R8I','R16UI','R16I','R32UI','R32I','RG8','RG8_SNORM','RG16F','RG32F','RG8UI','RG8I','RG16UI','RG16I','RG32UI','RG32I','RGB8','SRGB8','RGB565','RGB8_SNORM','R11F_G11F_B10F','RGB9_E5','RGB16F','RGB32F','RGB8UI','RGB8I','RGB16UI','RGB16I','RGB32UI','RGB32I','RGBA8','SRGB8_ALPHA8','RGBA8_SNORM','RGB5_A1','RGBA4','RGB10_A2','RGBA16F','RGBA32F','RGBA8UI','RGBA8I','RGB10_A2UI','RGBA16UI','RGBA16I','RGBA32I','RGBA32UI','DEPTH_COMPONENT16','DEPTH_COMPONENT24','DEPTH_COMPONENT32F','DEPTH24_STENCIL8','DEPTH32F_STENCIL8','RGB','RGBA','LUMINANCE_ALPHA','LUMINANCE','ALPHA'];
      const K=['UNSIGNED_BYTE','BYTE','HALF_FLOAT','FLOAT','UNSIGNED_SHORT','SHORT','UNSIGNED_INT','INT','UNSIGNED_SHORT_5_6_5','UNSIGNED_SHORT_4_4_4_4','UNSIGNED_SHORT_5_5_5_1','UNSIGNED_INT_2_10_10_10_REV','UNSIGNED_INT_10F_11F_11F_REV','UNSIGNED_INT_5_9_9_9_REV','UNSIGNED_INT_24_8','FLOAT_32_UNSIGNED_INT_24_8_REV'];
      const fmt=f=>{ if(f.startsWith('DEPTH')) return f.includes('STENCIL')?'DEPTH_STENCIL':'DEPTH_COMPONENT'; if(['RGB','RGBA','LUMINANCE_ALPHA','LUMINANCE','ALPHA'].includes(f)) return f; const i=/(UI|I)$/.test(f)?'_INTEGER':''; const b=f.startsWith('SRGB8_A')||f.startsWith('RGBA')||f.startsWith('RGB5_A')||f.startsWith('RGB10')?'RGBA':f.startsWith('RGB')||f.startsWith('SRGB')||f.startsWith('R11')?'RGB':f.startsWith('RG')?'RG':'RED'; return b+i; };
      const t=g.createTexture(); g.bindTexture(g.TEXTURE_2D,t);
      for (const src of ['canvas','imagedata']) for (const f of F) { let l=f+':'; for (const k of K) { g.texImage2D(g.TEXTURE_2D,0,g[f],g[fmt(f)],g[k],src=='canvas'?c:x.getImageData(0,0,2,2)); const e=g.getError(); if (e!=1282) l+=' '+k+'='+e; } out.push(src+' '+l); }
      g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,null);
      const b=g.createBuffer(); g.bindBuffer(g.PIXEL_UNPACK_BUFFER,b); g.bufferData(g.PIXEL_UNPACK_BUFFER,64,g.STATIC_DRAW);
      g.texSubImage2D(g.TEXTURE_2D,0,0,0,g.RGBA,g.UNSIGNED_BYTE,c); out.push('pbo canvas '+g.getError());
      g.texSubImage2D(g.TEXTURE_2D,0,0,0,g.RGBA,g.UNSIGNED_BYTE,x.getImageData(0,0,2,2)); out.push('pbo imagedata '+g.getError());
      g.texSubImage2D(g.TEXTURE_2D,0,0,0,2,2,g.RGBA,g.UNSIGNED_BYTE,new Uint8Array(16)); out.push('pbo view '+g.getError());
      g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,null); out.push('pbo null '+g.getError());
      g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,-1); out.push('pbo -1 '+g.getError());
      for (const p of ['UNPACK_FLIP_Y_WEBGL','UNPACK_PREMULTIPLY_ALPHA_WEBGL']) { g.pixelStorei(g[p],1); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,0); out.push('pbo '+p+' '+g.getError()); g.pixelStorei(g[p],0);}
      g.bindBuffer(g.PIXEL_UNPACK_BUFFER,null); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,0); out.push('no pbo '+g.getError());
      for (const k of K) { const r=[]; for (const f of ['RGBA','RGB','RED','RGBA_INTEGER','ALPHA','DEPTH_COMPONENT','DEPTH_STENCIL','LUMINANCE']) { g.bindBuffer(g.PIXEL_PACK_BUFFER,b); g.readPixels(0,0,1,1,g[f],g[k],0); r.push(g.getError()); } out.push('read '+k+' '+r); }
      return out.join('\n');
    },
    'fragment outputs, vertex numbers': async () => {
      const out=[]; const g=document.createElement('canvas').getContext('webgl2');
      const sh=(t,s)=>{const x=g.createShader(t); g.shaderSource(x,s); g.compileShader(x); return x;};
      const pr=(v,f)=>{const p=g.createProgram(); g.attachShader(p,sh(g.VERTEX_SHADER,v)); g.attachShader(p,sh(g.FRAGMENT_SHADER,f)); g.linkProgram(p); if(!g.getProgramParameter(p,g.LINK_STATUS)) out.push(g.getProgramInfoLog(p)); return p;};
      const v1='attribute vec4 a; void main(){gl_Position=a;}', v3='#version 300 es\nin vec4 a; void main(){gl_Position=a;}';
      const P={ frag:pr(v1,'precision mediump float; void main(){gl_FragColor=vec4(1);}'), none1:pr(v1,'void main(){}'), data0:pr(v1,'precision mediump float; void main(){gl_FragData[0]=vec4(1);}'), one:pr(v3,'#version 300 es\nprecision mediump float; out vec4 o; void main(){o=vec4(1);}'), none3:pr(v3,'#version 300 es\nvoid main(){}'), unused:pr(v3,'#version 300 es\nprecision mediump float; out vec4 o; void main(){}'), second:pr(v3,'#version 300 es\nprecision mediump float; layout(location=1) out vec4 o; void main(){o=vec4(1);}') };
      const fb=g.createFramebuffer(); g.bindFramebuffer(g.FRAMEBUFFER,fb);
      for (const i of [0,1]) { const t=g.createTexture(); g.bindTexture(g.TEXTURE_2D,t); g.texStorage2D(g.TEXTURE_2D,1,g.RGBA8,2,2); g.framebufferTexture2D(g.FRAMEBUFFER,g.COLOR_ATTACHMENT0+i,g.TEXTURE_2D,t,0); }
      g.bindTexture(g.TEXTURE_2D,null);
      const A=g.COLOR_ATTACHMENT0;
      for (const [n,p] of Object.entries(P)) { g.useProgram(p); const r=[]; for (const b of [[A],[A,A+1],[g.NONE,A+1],[g.NONE]]) for (const m of [1,0]) { g.drawBuffers(b); g.colorMask(m,m,m,m); g.drawArrays(g.TRIANGLES,0,3); r.push(g.getError()); } out.push(n+' '+r); }
      g.colorMask(1,1,1,1); g.bindFramebuffer(g.FRAMEBUFFER,null);
      for (const [n,p] of Object.entries(P)) { g.useProgram(p); g.drawArrays(g.TRIANGLES,0,3); out.push('screen '+n+' '+g.getError()); }
      const id=pr('#version 300 es\nvoid main(){gl_PointSize=1.; gl_Position=vec4(float(gl_VertexID));}','#version 300 es\nprecision mediump float; out vec4 o; void main(){o=vec4(1);}'); g.useProgram(id);
      g.enable(g.RASTERIZER_DISCARD);
      for (const [f,c] of [[0,1],[2147483647,1],[2147483646,1],[2147483646,2],[2147483640,7],[-1,1],[2147483647,2]]) { g.drawArrays(g.POINTS,f,c); out.push('first '+f+' '+c+' '+g.getError()); }
      return out.join('\n');
    },
    'an unpack buffer': async () => {
      const out=[]; const g=document.createElement('canvas').getContext('webgl2');
      const c=document.createElement('canvas'); c.width=c.height=2; const x=c.getContext('2d'); const d=x.getImageData(0,0,2,2); const im=new Image(); const v=document.createElement('video');
      const t=g.createTexture(); g.bindTexture(g.TEXTURE_2D,t); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,null);
      const b=g.createBuffer(); g.bindBuffer(g.PIXEL_UNPACK_BUFFER,b); g.bufferData(g.PIXEL_UNPACK_BUFFER,64,g.STATIC_DRAW);
      const f=new VideoFrame(c,{timestamp:0});
      for (const [n,s] of Object.entries({c,d,im,v,f})) { console.log('- '+n); try { g.texSubImage2D(g.TEXTURE_2D,0,0,0,g.RGBA,g.UNSIGNED_BYTE,s); } catch(e) { out.push(n+' '+e.message); } out.push(n+' '+g.getError()); }
      console.log('- view'); g.texSubImage2D(g.TEXTURE_2D,0,0,0,2,2,g.RGBA,g.UNSIGNED_BYTE,new Uint8Array(16)); console.log('- null'); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,null);
      console.log('- neg'); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,-1); g.pixelStorei(g.UNPACK_FLIP_Y_WEBGL,1); console.log('- flip'); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,0); g.pixelStorei(g.UNPACK_FLIP_Y_WEBGL,0); g.pixelStorei(g.UNPACK_PREMULTIPLY_ALPHA_WEBGL,1); console.log('- pre'); g.texSubImage2D(g.TEXTURE_2D,0,0,0,2,2,g.RGBA,g.UNSIGNED_BYTE,0);
      g.pixelStorei(g.UNPACK_PREMULTIPLY_ALPHA_WEBGL,0); g.bindBuffer(g.PIXEL_UNPACK_BUFFER,null); console.log('- im'); g.texSubImage2D(g.TEXTURE_2D,0,0,0,g.RGBA,g.UNSIGNED_BYTE,im); console.log('- v'); g.texSubImage2D(g.TEXTURE_2D,0,0,0,g.RGBA,g.UNSIGNED_BYTE,v);
      console.log('- no pbo'); g.texImage2D(g.TEXTURE_2D,0,g.RGBA8,2,2,0,g.RGBA,g.UNSIGNED_BYTE,0);
      return out.join('\n');
    },
  };
  const out = [];
  for (const [name, run] of Object.entries(groups)) {
    out.push('== ' + name, await run());
  }
  return out.join('\n').split('\n').filter((l) => !/^ERROR/.test(l)).join('\n'); // (the first error of a shader is enough)
})()
