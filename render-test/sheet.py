import sys, cairo
src,out,names=sys.argv[1],sys.argv[2],sys.argv[3:]
sh=cairo.ImageSurface(cairo.FORMAT_RGB24,1960,((len(names)+2)//3)*350+10); c=cairo.Context(sh); c.set_source_rgb(.2,.2,.2); c.paint(); c.scale(2,2)
for i,n in enumerate(names):
    d=open(f'{src}/{n}.ppm','rb').read()[-320*170*3:]
    b=bytearray(320*170*4)
    b[0::4]=d[2::3]; b[1::4]=d[1::3]; b[2::4]=d[0::3]
    s=cairo.ImageSurface.create_for_data(b,cairo.FORMAT_RGB24,320,170,1280)
    c.set_source_surface(s,5+(i%3)*325,5+(i//3)*175); c.get_source().set_filter(cairo.FILTER_NEAREST); c.paint()
sh.write_to_png(out)
