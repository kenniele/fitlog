import { DoubleSide, GLSL3, Matrix3, Matrix4, RawShaderMaterial, Vector3 } from "three";

// Kinetic's authored material IDs are per vertex, including the individual muscle groups.
// Light directions are in camera space so the model stays readable while the camera orbits.
export function studioMaterial(jointCount: number) {
  return new RawShaderMaterial({
    glslVersion: GLSL3,
    side: DoubleSide,
    uniforms: {
      joints: { value: new Float32Array(jointCount * 16) },
      vp: { value: new Matrix4() },
      cameraBasis: { value: new Matrix3() },
      eye: { value: new Vector3() },
      opacity: { value: 1 },
    },
    vertexShader: `
      precision highp float;
      precision highp int;
      in vec3 position, nor;
      in vec4 ix, wt;
      in float matid;
      uniform mat4 joints[${jointCount}], vp;
      uniform mat3 cameraBasis;
      uniform vec3 eye;
      out vec3 normalView, eyeView, restPosition;
      flat out int materialId;
      void main() {
        ivec4 j = ivec4(ix);
        mat4 pose = wt.x*joints[j.x] + wt.y*joints[j.y] + wt.z*joints[j.z] + wt.w*joints[j.w];
        vec4 world = pose * vec4(position, 1.);
        gl_Position = vp * world;
        normalView = cameraBasis * mat3(pose) * nor;
        eyeView = cameraBasis * (eye-world.xyz);
        restPosition = position;
        materialId = int(matid + .5);
      }`,
    fragmentShader: `
      precision highp float;
      precision highp int;
      in vec3 normalView, eyeView, restPosition;
      flat in int materialId;
      out vec4 pixel;
      uniform float opacity;
      const vec3 palette[16] = vec3[16](
        vec3(.51,.555,.585), vec3(.029,.044,.065), vec3(.064,.082,.11), vec3(.037,.045,.059),
        vec3(.49,.53,.56), vec3(.045,.061,.084), vec3(.027,.037,.05), vec3(.013,.019,.027),
        vec3(.18,.22,.26), vec3(.015,.57,.99), vec3(.13,.175,.2), vec3(.67,.695,.66),
        vec3(.207,.237,.268), vec3(.012,.43,.98), vec3(.94,.39,.083), vec3(.19,.62,.54));
      void main() {
        int id = clamp(materialId,0,15);
        if (id<2 && abs(restPosition.x)<.36) id=restPosition.y>=1.279?0:(restPosition.y>1.25?7:1);
        vec3 n=normalize(normalView), v=normalize(eyeView);
        if(dot(n,v)<-.1) n=-n;
        vec3 albedo=palette[id];
        vec3 key=normalize(vec3(-.72,.81,.39)), fill=normalize(vec3(.82,.33,.2));
        vec3 rim=normalize(vec3(.73,.38,-.72)), rim2=normalize(vec3(-.95,.36,-.39));
        bool metal=(id==4 || id==5 || id==8);
        float diffuse=pow(clamp((dot(n,key)+.17)/1.17,0.,1.),1.6);
        float fresnel=pow(1.-clamp(dot(n,v),0.,1.),3.);
        vec3 light=albedo*(vec3(.49,.63,.83)*(metal?.075:.15)*(.86+.47*n.y)
          + vec3(1.,.959,.903)*diffuse*1.31 + vec3(.48,.69,.98)*max(dot(n,fill),0.)*.45);
        vec3 r=reflect(-v,n);
        vec3 spec=vec3(1.,.97,.935)*pow(max(dot(r,normalize(vec3(-.52,.83,.03))),0.),metal?17.:9.)*.225;
        spec+=vec3(.54,.77,1.)*pow(max(dot(r,normalize(vec3(.78,.28,-.45))),0.),12.)*.31;
        if(metal) {
          float band=1.6*pow(max(1.-abs(r.y-.51),0.),15.)+.79*pow(max(1.-abs(r.y+.65),0.),14.);
          spec=spec*1.35+albedo*(vec3(.83,.9,1.)*band*1.7+.05);
        }
        if(id==1 || id==3 || id==6 || id==7) spec*=.36;
        if(id==0 || id==11) spec*=.68;
        if(id==9) light+=albedo*.63;
        if(id>=12) {
          light*=1.+.065*sin(restPosition.y*1830.+sin(restPosition.x*45.)*5.+restPosition.x*513.+restPosition.z*852.);
          if(id>=13) light+=albedo*.21;
          spec*=.58;
        }
        vec3 c=light+spec+(.35+fresnel)*(.14+min(albedo.g,.5))*(
          vec3(.19,.61,1.)*pow(max(dot(n,rim),0.),2.)*4.6 +
          vec3(.67,.85,1.)*pow(max(dot(n,rim2),0.),2.)*2.7)+fresnel*vec3(.05,.074,.108);
        c=c*(2.15*c+.046)/(c*(2.11*c+.69)+.15);
        pixel=vec4(pow(max(vec3(0.),c),vec3(.469)),opacity);
      }`,
  });
}
